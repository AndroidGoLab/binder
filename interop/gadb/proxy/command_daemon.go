//go:build linux

package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"github.com/creack/pty"
	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/xaionaro-go/observability"

	"github.com/AndroidGoLab/binder/binder/shellcommand"
	"github.com/AndroidGoLab/binder/servicemanager"
)

const (
	// signalExitBase is added to a killing signal's number to form the
	// exit status, as shells report it.
	signalExitBase = 128
	// procStatSessionField is the session ID's index among the
	// /proc/<pid>/stat fields after the parenthesized command name
	// (state, ppid, pgrp, session).
	procStatSessionField = 3
	// procStateZombie is the /proc/<pid>/stat state of a dead, unreaped
	// process.
	procStateZombie = 'Z'
)

// errHostGone marks a session that ended because the host disconnected;
// there is nobody left to report to.
//
// Example: errors.Is(context.Cause(ctx), errHostGone) after the host closed.
var errHostGone = errors.New("host disconnected")

// serveCommand runs one command session on conn; the session owns conn
// until the command finishes.
//
// TODO: a frame write to a host that vanished without FIN/RST blocks
// until TCP gives up (as does OutputPipe.Close behind it); set
// TCP_USER_TIMEOUT or keepalive on proxyd connections.
//
// Example: handleConnection hands over after reading commandRequestMarker.
func (d *Daemon) serveCommand(
	ctx context.Context,
	conn net.Conn,
) {
	ctx, endSession := context.WithCancelCause(ctx)
	defer endSession(nil)
	frames := &commandFrameWriter{w: conn}

	code, err := d.runCommand(ctx, conn, frames, endSession)
	cause := context.Cause(ctx)
	switch {
	case cause != nil && errors.Is(cause, errHostGone):
		logger.Debugf(ctx, "command session: %v", cause)
		return
	case cause != nil:
		// The session was ended for a reason of its own: report that
		// rather than the exit status of the command it killed.
		err = cause
	}
	if err != nil {
		logger.Warnf(ctx, "command session: %v", err)
		if werr := frames.writeFrame(commandStreamError, []byte(err.Error())); werr != nil {
			logger.Debugf(ctx, "writing command error: %v", werr)
		}
		return
	}
	if err := frames.writeFrame(commandStreamExit, binary.BigEndian.AppendUint32(nil, uint32(code))); err != nil {
		logger.Debugf(ctx, "writing command exit status: %v", err)
	}
}

// runCommand reads the request, starts the session's host reader and
// runs the command until it finishes.
//
// Example: serveCommand's body.
func (d *Daemon) runCommand(
	ctx context.Context,
	conn net.Conn,
	frames *commandFrameWriter,
	endSession context.CancelCauseFunc,
) (ExitCode, error) {
	req, err := readCommandRequest(conn)
	if err != nil {
		return 0, err
	}
	logger.Debugf(ctx, "command request: kind=%d args=%q tty=%v", req.Kind, req.Args, req.TTY != nil)

	stdin := make(chan []byte, stdinWindowFrames)
	observability.Go(ctx,
		// Read host frames for the whole session, so a disconnect is seen
		// at once however far stdin delivery lags.
		//
		// Example: the host closes the connection during `sleep 300`.
		func(ctx context.Context) {
			readHostFrames(conn, stdin, endSession)
		})

	session := commandSession{frames: frames, stdin: stdin, endSession: endSession}
	switch {
	case req.TTY != nil:
		return session.runTerminal(ctx, req)
	default:
		return d.runPiped(ctx, session, req)
	}
}

// readHostFrames reads host frames until the connection ends, queueing
// stdin frames and ending the session on a disconnect or a protocol
// violation.
//
// Example: runCommand's host reader.
func readHostFrames(
	conn net.Conn,
	stdin chan<- []byte,
	endSession context.CancelCauseFunc,
) {
	for {
		stream, data, err := readCommandFrame(conn)
		if err != nil {
			endSession(fmt.Errorf("%w: %w", errHostGone, err))
			return
		}
		if stream != commandStreamStdin {
			endSession(fmt.Errorf("protocol violation: host sent stream %d", stream))
			return
		}
		select {
		case stdin <- data:
		default:
			endSession(fmt.Errorf("protocol violation: host overran its stdin window of %d frames", stdinWindowFrames))
			return
		}
	}
}

// commandSession is what the runners share: the output frames, the
// queued stdin frames and the session's end.
//
// Example: commandSession{frames, stdin, endSession}.runTerminal(ctx, req).
type commandSession struct {
	frames     *commandFrameWriter
	stdin      <-chan []byte
	endSession context.CancelCauseFunc
}

// runPiped runs an exec command or a shell command with a stdin pipe
// fed from the host.
//
// Example: `id`, or `thermalservice override-status 0`.
func (d *Daemon) runPiped(
	ctx context.Context,
	session commandSession,
	req CommandRequest,
) (_ ExitCode, _err error) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("stdin pipe: %w", err)
	}
	defer
	// Release our read end once the command no longer needs it.
	//
	// Example: after `id` exits.
	func() {
		if err := stdinR.Close(); err != nil {
			_err = errors.Join(_err, fmt.Errorf("closing stdin: %w", err))
		}
	}()
	delivery := session.startStdinDelivery(ctx, stdinW, true)
	defer
	// Stop stdin delivery and close the pipe's write end.
	//
	// Example: after the command exited.
	func() { _err = errors.Join(_err, delivery.Finish()) }()

	stdout := commandStreamWriter{frames: session.frames, stream: commandStreamStdout}
	stderr := commandStreamWriter{frames: session.frames, stream: commandStreamStderr}
	switch req.Kind {
	case CommandKindShellCommand:
		svc, err := d.sm.GetService(ctx, servicemanager.ServiceName(req.Args[0]))
		if err != nil {
			return 0, err
		}
		code, err := shellcommand.Run(ctx, svc, req.Args[1:], shellcommand.Stdio{Stdin: stdinR, Stdout: stdout, Stderr: stderr})
		return ExitCode(code), err
	case CommandKindExec:
		cmd, err := execCommand(req.Args)
		if err != nil {
			return 0, err
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdout, stderr
		if err := cmd.Start(); err != nil {
			return 0, fmt.Errorf("starting %q: %w", cmd.Path, err)
		}
		stopKill := killSessionOnEnd(ctx, cmd.Process.Pid)
		// Wait also waits for the output copiers, so a leftover job
		// holding stdout keeps it here until the host disconnects.
		waitErr := cmd.Wait()
		stopKill()
		return waitExitCode(waitErr)
	default:
		return 0, fmt.Errorf("unknown command kind %d", req.Kind)
	}
}

// runTerminal runs an exec command on a new pseudo-terminal.
//
// Example: an interactive shell.
func (session commandSession) runTerminal(
	ctx context.Context,
	req CommandRequest,
) (_ ExitCode, _err error) {
	if req.Kind != CommandKindExec {
		return 0, fmt.Errorf("command kind %d cannot run on a terminal", req.Kind)
	}
	cmd, err := execCommand(req.Args)
	if err != nil {
		return 0, err
	}
	// StartWithSize keeps execCommand's Setsid, adds the terminal as the
	// controlling tty, and closes our tty copy so the master sees EOF
	// once the session's side is gone.
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: req.TTY.Rows, Cols: req.TTY.Cols})
	if err != nil {
		return 0, fmt.Errorf("starting %q on a terminal: %w", cmd.Path, err)
	}
	stopKill := killSessionOnEnd(ctx, cmd.Process.Pid)
	delivery := session.startStdinDelivery(ctx, master, false)

	outputDone := make(chan error, 1)
	observability.Go(ctx,
		// Forward terminal output until every slave holder closed it.
		//
		// Example: the shell prompt.
		func(context.Context) {
			_, err := io.Copy(commandStreamWriter{frames: session.frames, stream: commandStreamStdout}, master)
			outputDone <- err
		})

	code, err := waitExitCode(cmd.Wait())
	outErr := <-outputDone
	stopKill()
	err = errors.Join(err, delivery.Finish())
	// Linux reports a hung-up master as EIO once the last slave closes.
	if outErr != nil && !errors.Is(outErr, syscall.EIO) {
		err = errors.Join(err, fmt.Errorf("terminal output: %w", outErr))
	}
	return code, err
}

// stdinDelivery writes the session's queued stdin frames into one
// destination, acknowledging each, until Finish.
//
// Example: feeding a command's stdin pipe.
type stdinDelivery struct {
	dst  io.WriteCloser
	stop chan struct{}
	done chan struct{}
}

// startStdinDelivery starts delivering stdin into dst; on the EOF frame
// it closes dst when closeOnEOF (a pipe) and ignores it otherwise (a
// terminal).
//
// Example: session.startStdinDelivery(ctx, stdinW, true).
func (session commandSession) startStdinDelivery(
	ctx context.Context,
	dst io.WriteCloser,
	closeOnEOF bool,
) *stdinDelivery {
	delivery := &stdinDelivery{dst: dst, stop: make(chan struct{}), done: make(chan struct{})}
	observability.Go(ctx,
		// Deliver and acknowledge stdin frames until Finish.
		//
		// Example: keystrokes reaching a shell.
		func(ctx context.Context) {
			defer close(delivery.done)
			delivery.run(ctx, session, closeOnEOF)
		})
	return delivery
}

// run is the delivery loop: each frame is written (or discarded once the
// input is gone) and then acknowledged.
//
// Example: started by startStdinDelivery.
func (delivery *stdinDelivery) run(
	ctx context.Context,
	session commandSession,
	closeOnEOF bool,
) {
	inputGone := false
	for {
		var data []byte
		select {
		case data = <-session.stdin:
		case <-delivery.stop:
			return
		}
		switch {
		case inputGone:
		case len(data) == 0 && closeOnEOF:
			inputGone = true
			if err := delivery.dst.Close(); err != nil {
				session.endSession(fmt.Errorf("closing stdin: %w", err))
				return
			}
		case len(data) == 0:
		default:
			_, err := delivery.dst.Write(data)
			switch {
			case err == nil:
			case errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.EIO):
				// Nobody reads the pipe (EPIPE) or the terminal's slave
				// side is gone (EIO): discard further input.
				logger.Debugf(ctx, "stdin no longer read: %v", err)
				inputGone = true
			default:
				select {
				case <-delivery.stop:
					return // Finish closed dst under a blocked write.
				default:
				}
				session.endSession(fmt.Errorf("writing stdin: %w", err))
				return
			}
		}
		if err := session.frames.writeFrame(commandStreamStdinAck, nil); err != nil {
			session.endSession(fmt.Errorf("%w: %w", errHostGone, err))
			return
		}
	}
}

// Finish stops the delivery, closes its destination (unblocking a
// pending write) and waits for the loop to end.
//
// Example: deferred by the runner once the command finished.
func (delivery *stdinDelivery) Finish() error {
	close(delivery.stop)
	err := delivery.dst.Close()
	<-delivery.done
	if err != nil && !errors.Is(err, os.ErrClosed) {
		return fmt.Errorf("closing stdin: %w", err)
	}
	return nil
}

// killSessionOnEnd kills every process of session sid when ctx ends,
// until the returned stop is called.
//
// Example: stop := killSessionOnEnd(ctx, cmd.Process.Pid); cmd.Wait(); stop().
func killSessionOnEnd(
	ctx context.Context,
	sid int,
) (stop func() bool) {
	return context.AfterFunc(ctx,
		// Kill the session the host abandoned.
		//
		// Example: the host disconnects while `sleep 300 &` holds stdout.
		func() {
			if err := killSession(sid); err != nil {
				logger.Warnf(ctx, "killing session %d: %v", sid, err)
			}
		})
}

// execCommand builds the command for args, or a shell for none (as
// `adb shell` does: interactive on a terminal, reading stdin otherwise),
// as the leader of a new session so killSession reaches everything it
// starts, including job-controlled background jobs in their own groups.
//
// Example: execCommand([]string{"id"}).
func execCommand(args []string) (*exec.Cmd, error) {
	if len(args) == 0 {
		shell, err := findShell()
		if err != nil {
			return nil, err
		}
		args = []string{shell}
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, nil
}

// killSession sends SIGKILL to every live process of session sid,
// rescanning until a pass finds no member it has not signalled, so a
// process forked during a pass is caught too. The session ID stays a
// valid identity while any member lives: Linux keeps a pid reserved
// while any task uses it as its session ID.
//
// Example: killSession(leader.Pid) when the host disconnects.
func killSession(sid int) error {
	signalled := map[int]struct{}{}
	for {
		found, err := killSessionPass(sid, signalled)
		if err != nil || !found {
			return err
		}
	}
}

// killSessionPass scans /proc once, signalling members of sid not yet in
// signalled; it reports whether it signalled any.
//
// Example: one iteration of killSession.
func killSessionPass(
	sid int,
	signalled map[int]struct{},
) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, fmt.Errorf("listing processes: %w", err)
	}
	found := false
	var errs []error
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue // not a process directory
		}
		if _, ok := signalled[pid]; ok {
			continue
		}
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		switch {
		case err == nil:
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ESRCH):
			continue // exited meanwhile
		default:
			errs = append(errs, fmt.Errorf("reading process %d: %w", pid, err))
			continue
		}
		st, err := parseProcStat(stat)
		if err != nil {
			errs = append(errs, fmt.Errorf("process %d: %w", pid, err))
			continue
		}
		if st.Session != sid || st.State == procStateZombie {
			continue
		}
		signalled[pid] = struct{}{}
		found = true
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			errs = append(errs, fmt.Errorf("killing %d: %w", pid, err))
		}
	}
	return found, errors.Join(errs...)
}

// procStat is the part of /proc/<pid>/stat killSession needs.
//
// Example: procStat{State: 'S', Session: 42}.
type procStat struct {
	State   byte
	Session int
}

// parseProcStat parses a /proc/<pid>/stat line. Fields after the
// parenthesized command name (which may itself contain parentheses) are
// state, ppid, pgrp, session, ….
//
// Example: parseProcStat([]byte("42 (sh) S 1 42 42 0 ...")) -> {State: 'S', Session: 42}.
func parseProcStat(stat []byte) (procStat, error) {
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return procStat{}, fmt.Errorf("malformed stat %q: no command name", stat)
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) <= procStatSessionField || len(fields[0]) != 1 {
		return procStat{}, fmt.Errorf("malformed stat %q: too few fields", stat)
	}
	sid, err := strconv.Atoi(string(fields[procStatSessionField]))
	if err != nil {
		return procStat{}, fmt.Errorf("malformed stat %q: session: %w", stat, err)
	}
	return procStat{State: fields[0][0], Session: sid}, nil
}

// findShell returns the first existing shell: Android's, then a generic
// Linux one.
//
// Example: /system/bin/sh on Android.
func findShell() (string, error) {
	shells := []string{"/system/bin/sh", "/bin/sh"}
	for _, shell := range shells {
		_, err := os.Stat(shell)
		switch {
		case err == nil:
			return shell, nil
		case errors.Is(err, fs.ErrNotExist):
		default:
			return "", fmt.Errorf("checking %s: %w", shell, err)
		}
	}
	return "", fmt.Errorf("no shell found among %q", shells)
}

// waitExitCode turns a process wait result into its exit status; a
// signal death maps to signalExitBase+signal as shells report it.
//
// Example: waitExitCode(cmd.Wait()).
func waitExitCode(err error) (ExitCode, error) {
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exitErr):
		status, ok := exitErr.Sys().(syscall.WaitStatus)
		if ok && status.Signaled() {
			return ExitCode(signalExitBase + int32(status.Signal())), nil
		}
		return ExitCode(exitErr.ExitCode()), nil
	default:
		return 0, err
	}
}
