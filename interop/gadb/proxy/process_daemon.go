//go:build linux

package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/xaionaro-go/observability"

	"github.com/creack/pty"

	"github.com/AndroidGoLab/binder/binder/shellcommand"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// shells are tried in order for an exec request without Args: Android's
// shell first, then a generic Linux one.
var shells = []string{"/system/bin/sh", "/bin/sh"}

// serveProcess runs one process session on conn; the session owns conn
// until the process exits.
//
// Example: handleConnection hands over after reading processRequestMarker.
func (d *Daemon) serveProcess(
	ctx context.Context,
	conn net.Conn,
) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	frames := &processFrameWriter{w: conn}

	code, err := d.runProcess(ctx, conn, frames, cancel)
	if err != nil {
		logger.Warnf(ctx, "process session: %v", err)
		if werr := frames.writeFrame(processStreamError, []byte(err.Error())); werr != nil {
			logger.Debugf(ctx, "writing process error: %v", werr)
		}
		return
	}
	if err := frames.writeFrame(processStreamExit, binary.BigEndian.AppendUint32(nil, uint32(code))); err != nil {
		logger.Debugf(ctx, "writing process exit: %v", err)
	}
}

// runProcess reads the request and runs it until it exits.
//
// Example: serveProcess's body.
func (d *Daemon) runProcess(
	ctx context.Context,
	conn net.Conn,
	frames *processFrameWriter,
	endSession context.CancelFunc,
) (ExitCode, error) {
	req, err := readProcessRequest(conn)
	if err != nil {
		return 0, err
	}
	logger.Debugf(ctx, "process request: kind=%d args=%q tty=%v", req.Kind, req.Args, req.TTY != nil)

	switch {
	case req.TTY != nil:
		return runTerminalProcess(ctx, conn, frames, req, endSession)
	default:
		return d.runPipedProcess(ctx, conn, frames, req, endSession)
	}
}

// runPipedProcess runs a process whose stdin is a pipe fed from stdin frames.
//
// Example: `id`, or a shell command reading no input.
func (d *Daemon) runPipedProcess(
	ctx context.Context,
	conn net.Conn,
	frames *processFrameWriter,
	req ProcessRequest,
	endSession context.CancelFunc,
) (ExitCode, error) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("stdin pipe: %w", err)
	}
	defer stdinR.Close()
	observability.Go(ctx,
		// Feed stdin frames; a lost connection ends the session.
		//
		// Example: the host's piped input.
		func(ctx context.Context) {
			defer stdinW.Close()
			copyStdinFrames(ctx, conn, stdinW, true, endSession)
		})

	stdout := processStreamWriter{frames: frames, stream: processStreamStdout}
	stderr := processStreamWriter{frames: frames, stream: processStreamStderr}
	switch req.Kind {
	case ProcessKindShellCommand:
		svc, err := d.sm.GetService(ctx, servicemanager.ServiceName(req.Args[0]))
		if err != nil {
			return 0, err
		}
		code, err := shellcommand.Run(ctx, svc, req.Args[1:], shellcommand.Stdio{Stdin: stdinR, Stdout: stdout, Stderr: stderr})
		return ExitCode(code), err
	case ProcessKindExec:
		cmd, err := execCommand(ctx, req.Args)
		if err != nil {
			return 0, err
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdout, stderr
		// Its own session, so a disconnect kills everything it started.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return waitExitCode(cmd.Run())
	default:
		return 0, fmt.Errorf("unknown process kind %d", req.Kind)
	}
}

// runTerminalProcess runs an exec process on a new pseudo-terminal.
//
// Example: an interactive shell.
func runTerminalProcess(
	ctx context.Context,
	conn net.Conn,
	frames *processFrameWriter,
	req ProcessRequest,
	endSession context.CancelFunc,
) (ExitCode, error) {
	cmd, err := execCommand(ctx, req.Args)
	if err != nil {
		return 0, err
	}
	// StartWithSize makes the process a session (and process group) leader
	// with the terminal as its controlling tty, and closes our tty copy so
	// the master sees EOF once the process side is gone.
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: req.TTY.Rows, Cols: req.TTY.Cols})
	if err != nil {
		return 0, fmt.Errorf("starting %q on a terminal: %w", cmd.Path, err)
	}
	defer master.Close()

	observability.Go(ctx,
		// Feed keystrokes; EOF is meaningless on a terminal and is ignored.
		//
		// Example: the host's raw terminal input.
		func(ctx context.Context) {
			copyStdinFrames(ctx, conn, master, false, endSession)
		})
	outputDone := make(chan error, 1)
	observability.Go(ctx,
		// Forward terminal output until every slave holder closed it.
		//
		// Example: the shell prompt.
		func(context.Context) {
			_, err := io.Copy(processStreamWriter{frames: frames, stream: processStreamStdout}, master)
			outputDone <- err
		})

	code, err := waitExitCode(cmd.Wait())
	// Linux reports a hung-up master as EIO once the last slave closes.
	if outErr := <-outputDone; outErr != nil && !errors.Is(outErr, syscall.EIO) {
		return code, errors.Join(err, fmt.Errorf("terminal output: %w", outErr))
	}
	return code, err
}

// copyStdinFrames writes stdin frames into dst until the host disconnects,
// then calls endSession to kill the process. On an EOF frame it closes dst
// when closeOnEOF (a pipe) and keeps reading to notice the disconnect.
//
// Example: feeding a pipe (closeOnEOF) or a terminal.
func copyStdinFrames(
	ctx context.Context,
	conn net.Conn,
	dst io.WriteCloser,
	closeOnEOF bool,
	endSession context.CancelFunc,
) {
	defer endSession()
	for {
		stream, data, err := readProcessFrame(conn)
		if err != nil {
			logger.Debugf(ctx, "reading stdin frame: %v; ending session", err)
			return
		}
		switch {
		case stream != processStreamStdin:
			logger.Debugf(ctx, "unexpected stream %d from host; ending session", stream)
			return
		case len(data) == 0 && closeOnEOF:
			if err := dst.Close(); err != nil {
				logger.Debugf(ctx, "closing stdin: %v", err)
			}
		case len(data) == 0:
		default:
			if _, err := dst.Write(data); err != nil {
				logger.Debugf(ctx, "writing stdin: %v; dropping input", err)
			}
		}
	}
}

// execCommand builds the command for args, or a shell for none (as
// `adb shell` does: interactive on a terminal, reading stdin otherwise).
// Cancelling ctx kills every process of the command's session; callers
// make it a session leader. A session rather than a process group:
// an interactive shell puts each background job into its own group.
//
// Example: execCommand(ctx, []string{"id"}).
func execCommand(
	ctx context.Context,
	args []string,
) (*exec.Cmd, error) {
	if len(args) == 0 {
		shell, err := findShell()
		if err != nil {
			return nil, err
		}
		args = []string{shell}
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Cancel = func() error {
		return killSession(cmd.Process.Pid)
	}
	return cmd, nil
}

// killSession sends SIGKILL to every process whose session ID is sid.
//
// Example: killSession(leader.Pid) when the client disconnects.
func killSession(sid int) error {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return fmt.Errorf("listing processes: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue // not a process directory
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue // exited meanwhile, or not ours to read
		}
		if processSession(stat) != sid {
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("killing %d: %w", pid, err))
		}
	}
	return errors.Join(errs...)
}

// processSession parses the session ID out of a /proc/<pid>/stat line,
// or returns -1. Fields after the parenthesized name are: state, ppid,
// pgrp, session.
//
// Example: processSession([]byte("42 (sh) S 1 42 42 ...")) == 42.
func processSession(stat []byte) int {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return -1
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 4 {
		return -1
	}
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		return -1
	}
	return sid
}

// findShell returns the first existing entry of shells.
//
// Example: /system/bin/sh on Android.
func findShell() (string, error) {
	for _, shell := range shells {
		if _, err := os.Stat(shell); err == nil {
			return shell, nil
		}
	}
	return "", fmt.Errorf("no shell found among %q", shells)
}

// waitExitCode turns a process wait result into its exit code; a signal
// death maps to 128+signal as shells report it.
//
// Example: waitExitCode(cmd.Run()).
func waitExitCode(err error) (ExitCode, error) {
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exitErr):
		status, ok := exitErr.Sys().(syscall.WaitStatus)
		if ok && status.Signaled() {
			return ExitCode(128 + int32(status.Signal())), nil
		}
		return ExitCode(exitErr.ExitCode()), nil
	default:
		return 0, err
	}
}
