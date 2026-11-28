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
	// exit code, as shells report it.
	//
	// Example: a SIGKILLed command exits 137.
	signalExitBase = 128
	// procStatSessionField is the session ID's index among the
	// /proc/<pid>/stat fields after the parenthesized command name
	// (state, ppid, pgrp, session).
	//
	// Example: fields[procStatSessionField] of "S 1 40 41 …" is "41".
	procStatSessionField = 3
)

// procState is a /proc/<pid>/stat process state letter.
//
// Example: 'S' for sleeping.
type procState byte

// procStateZombie is the state of a dead, unreaped process.
//
// Example: a killed job its parent has not waited for yet.
const procStateZombie procState = 'Z'

// errHostGone marks a session that ended because the host disconnected;
// there is nobody left to report to.
//
// Example: errors.Is(context.Cause(ctx), errHostGone) after the host closed.
var errHostGone = errors.New("host disconnected")

// errProtocolViolation marks a session the host broke the protocol of.
//
// Example: errors.Is(cause, errProtocolViolation) after an unknown frame.
var errProtocolViolation = errors.New("protocol violation")

// serveCommand runs one command session on conn. The session owns the
// connection for good: it closes conn when it returns.
//
// TODO: a frame write to a host that vanished without FIN/RST blocks
// until TCP gives up (as does OutputPipe.Close behind it); set
// TCP_USER_TIMEOUT or keepalive on proxyd connections.
//
// Example: serveConnection hands over after reading commandRequestMarker.
func (d *Daemon) serveCommand(
	ctx context.Context,
	conn net.Conn,
) {
	defer
	// Close the session's connection; a double close is expected.
	//
	// TODO: closing while host stdin is still unread makes the kernel
	// reset the connection, which can drop queued output and the exit
	// frame; shut down the write side after the final frame, then drain
	// host input until EOF before closing.
	//
	// Example: after the exit frame was written.
	func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			logger.Debugf(ctx, "closing command connection: %v", err)
		}
	}()
	ctx, endSession := context.WithCancelCause(ctx)
	defer endSession(nil)
	frames := &commandFrameWriter{w: conn}

	code, err := d.runCommand(ctx, conn, frames, endSession)
	cause := context.Cause(ctx)
	switch {
	case cause != nil && errors.Is(cause, errHostGone):
		logger.Debugf(ctx, "command session: %v (command: %v)", cause, err)
		return
	case cause != nil:
		// The session was ended for a reason of its own: report that
		// rather than the exit code of the command it killed.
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
		logger.Debugf(ctx, "writing command exit code: %v", err)
	}
}

// runCommand reads the request, starts the session's host reader and
// dispatches the request to its runner.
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
	switch req.Kind {
	case CommandKindShellCommand:
		return session.runShellCommand(ctx, d.sm, req)
	case CommandKindExec:
		if req.TTY != nil {
			return session.runTerminal(ctx, req)
		}
		return session.runExecPiped(ctx, req)
	default:
		return 0, fmt.Errorf("unknown command kind %d", req.Kind)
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
		switch {
		case err == nil:
		case errors.Is(err, errCommandFrameTooLarge):
			endSession(fmt.Errorf("%w: %w", errProtocolViolation, err))
			return
		default:
			endSession(fmt.Errorf("%w: %w", errHostGone, err))
			return
		}
		if stream != commandStreamStdin {
			endSession(fmt.Errorf("%w: host sent stream %d", errProtocolViolation, stream))
			return
		}
		select {
		case stdin <- data:
		default:
			endSession(fmt.Errorf("%w: host overran its stdin window of %d frames", errProtocolViolation, stdinWindowFrames))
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

// stdout is the session's stdout stream.
//
// Example: cmd.Stdout = session.stdout().
func (session commandSession) stdout() commandStreamWriter {
	return commandStreamWriter{frames: session.frames, stream: commandStreamStdout}
}

// stderr is the session's stderr stream.
//
// Example: cmd.Stderr = session.stderr().
func (session commandSession) stderr() commandStreamWriter {
	return commandStreamWriter{frames: session.frames, stream: commandStreamStderr}
}

// stdinPipe is a piped runner's stdin: the read end the command gets and
// the delivery feeding the write end from the host.
//
// Example: pipe, err := session.startStdinPipe(ctx); cmd.Stdin = pipe.R.
type stdinPipe struct {
	R        *os.File
	delivery *stdinDelivery
}

// startStdinPipe creates a piped runner's stdin pipe and starts
// delivering the host's stdin into its write end.
//
// Example: pipe, err := session.startStdinPipe(ctx); defer pipe.Close().
func (session commandSession) startStdinPipe(
	ctx context.Context,
) (*stdinPipe, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	return &stdinPipe{R: r, delivery: session.startStdinDelivery(ctx, w, stdinEOFClose)}, nil
}

// CloseRead closes the daemon's read end once the command has its own
// copy, so only the command keeps the pipe readable; a repeated close
// (os.ErrClosed) is not an error.
//
// Example: right after cmd.Start().
func (p *stdinPipe) CloseRead() error {
	if err := p.R.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return fmt.Errorf("closing stdin read end: %w", err)
	}
	return nil
}

// Close closes the read end (if CloseRead did not), stops the delivery
// and closes the write end.
//
// Example: deferred by the runner.
func (p *stdinPipe) Close() error {
	return errors.Join(p.CloseRead(), p.delivery.Finish())
}

// runShellCommand sends the request's shell command to its service with
// a stdin pipe fed from the host.
//
// Example: `thermalservice override-status 0`.
func (session commandSession) runShellCommand(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
	req CommandRequest,
) (_ ExitCode, _err error) {
	pipe, err := session.startStdinPipe(ctx)
	if err != nil {
		return 0, err
	}
	defer
	// Close the stdin pipe and stop its delivery.
	//
	// Example: after the result code arrived.
	func() { _err = errors.Join(_err, pipe.Close()) }()

	svc, err := sm.GetService(ctx, servicemanager.ServiceName(req.Args[0]))
	if err != nil {
		return 0, err
	}
	code, err := shellcommand.Run(ctx, svc, req.Args[1:], shellcommand.Stdio{Stdin: pipe.R, Stdout: session.stdout(), Stderr: session.stderr()})
	return ExitCode(code), err
}

// runExecPiped runs an exec command on pipes, with stdin fed from the
// host.
//
// Example: `id`.
func (session commandSession) runExecPiped(
	ctx context.Context,
	req CommandRequest,
) (_ ExitCode, _err error) {
	cmd, err := execCommand(req.Args)
	if err != nil {
		return 0, err
	}
	pipe, err := session.startStdinPipe(ctx)
	if err != nil {
		return 0, err
	}
	defer
	// Close the stdin pipe and stop its delivery.
	//
	// Example: after the command exited.
	func() { _err = errors.Join(_err, pipe.Close()) }()

	cmd.Stdin, cmd.Stdout, cmd.Stderr = pipe.R, session.stdout(), session.stderr()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("starting %q: %w", cmd.Path, err)
	}
	// Supervise the child before anything else can fail.
	stopKill := killProcessSessionOnEnd(ctx, cmd.Process.Pid)
	// The child has its own copy after Start (os/exec does not close a
	// caller-supplied *os.File); ours would keep the pipe readable.
	closeErr := pipe.CloseRead()
	// Wait also waits for the output copiers, so a leftover job
	// holding stdout keeps it here until the host disconnects.
	waitErr := cmd.Wait()
	stopKill()
	code, err := waitExitCode(waitErr)
	return code, errors.Join(err, closeErr)
}

// runTerminal runs an exec command on a new pseudo-terminal.
//
// Example: an interactive shell.
func (session commandSession) runTerminal(
	ctx context.Context,
	req CommandRequest,
) (_ ExitCode, _err error) {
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
	stopKill := killProcessSessionOnEnd(ctx, cmd.Process.Pid)
	delivery := session.startStdinDelivery(ctx, master, stdinEOFIgnore)

	outputDone := make(chan error, 1)
	observability.Go(ctx,
		// Forward terminal output until every slave holder closed it.
		//
		// Example: the shell prompt.
		func(context.Context) {
			_, err := io.Copy(session.stdout(), master)
			outputDone <- err
		})

	code, err := waitExitCode(cmd.Wait())
	// TODO: a slave holder the process-session kill cannot signal (another
	// uid) keeps the master open, so this wait and the session never end;
	// use a non-blocking master that is closed when the session ends.
	outErr := <-outputDone
	stopKill()
	err = errors.Join(err, delivery.Finish())
	// Linux reports a hung-up master as EIO once the last slave closes.
	if outErr != nil && !errors.Is(outErr, syscall.EIO) {
		err = errors.Join(err, fmt.Errorf("terminal output: %w", outErr))
	}
	return code, err
}

// stdinEOFPolicy says what a stdin delivery does with the host's EOF.
//
// Example: stdinEOFClose for a pipe.
type stdinEOFPolicy uint8

const (
	// stdinEOFClose closes the destination on the EOF frame and when the
	// session ends, so the reader sees EOF.
	//
	// Example: a command's stdin pipe.
	stdinEOFClose stdinEOFPolicy = iota + 1
	// stdinEOFIgnore ignores the EOF frame: a terminal has no EOF of its
	// own (Ctrl-D is data).
	//
	// Example: a pseudo-terminal master.
	stdinEOFIgnore
)

// stdinDelivery writes the session's queued stdin frames into one
// destination, acknowledging each, until Finish.
//
// Example: feeding a command's stdin pipe.
type stdinDelivery struct {
	dst       *os.File
	eofPolicy stdinEOFPolicy
	stop      chan struct{}
	done      chan struct{}
	// inputGone is set once the destination no longer takes input; it is
	// owned by the delivery goroutine.
	inputGone bool
}

// startStdinDelivery starts delivering stdin into dst under eofPolicy;
// under stdinEOFClose it also closes dst when the session ends.
//
// Example: session.startStdinDelivery(ctx, stdinW, stdinEOFClose).
func (session commandSession) startStdinDelivery(
	ctx context.Context,
	dst *os.File,
	eofPolicy stdinEOFPolicy,
) *stdinDelivery {
	delivery := &stdinDelivery{
		dst:       dst,
		eofPolicy: eofPolicy,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	switch eofPolicy {
	case stdinEOFClose:
		observability.Go(ctx,
			// Give a reader still blocked on stdin its EOF once the
			// session ends, also unblocking a pending write.
			//
			// Example: a shell command reading stdin when the host leaves.
			func(ctx context.Context) { delivery.closeAtSessionEnd(ctx) })
	case stdinEOFIgnore:
	default:
		panic(fmt.Sprintf("stdin delivery: unknown EOF policy %d", eofPolicy))
	}
	observability.Go(ctx,
		// Deliver and acknowledge stdin frames until Finish.
		//
		// Example: keystrokes reaching a shell.
		func(ctx context.Context) {
			defer close(delivery.done)
			delivery.run(ctx, session)
		})
	return delivery
}

// closeAtSessionEnd closes the destination when ctx ends, unless Finish
// comes first.
//
// Example: the host disconnects while a service reads stdin.
func (delivery *stdinDelivery) closeAtSessionEnd(ctx context.Context) {
	select {
	case <-ctx.Done():
		if err := delivery.closeDestination(); err != nil {
			logger.Debugf(ctx, "closing stdin at session end: %v", err)
		}
	case <-delivery.stop:
	}
}

// closeDestination closes the destination; it may run from the EOF
// frame, the session end and Finish, and a repeated close (os.ErrClosed)
// is not an error, as in binder.OutputPipe.Close.
//
// Example: a pipe's write end at the host's EOF.
func (delivery *stdinDelivery) closeDestination() error {
	if err := delivery.dst.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return fmt.Errorf("closing stdin destination: %w", err)
	}
	return nil
}

// run is the delivery loop: each frame is delivered, then acknowledged.
//
// Example: started by startStdinDelivery.
func (delivery *stdinDelivery) run(
	ctx context.Context,
	session commandSession,
) {
	for {
		data, ok := delivery.next(ctx, session.stdin)
		if !ok {
			return
		}
		if err := delivery.deliver(ctx, data); err != nil {
			session.endSession(err)
			return
		}
		if err := session.frames.writeFrame(commandStreamStdinAck, nil); err != nil {
			session.endSession(fmt.Errorf("%w: %w", errHostGone, err))
			return
		}
	}
}

// next waits for the next queued stdin frame; ok is false once Finish
// or the session end stops the delivery.
//
// Example: data, ok := delivery.next(ctx, session.stdin).
func (delivery *stdinDelivery) next(
	ctx context.Context,
	stdin <-chan []byte,
) (_ []byte, ok bool) {
	select {
	case data := <-stdin:
		return data, true
	case <-delivery.stop:
		return nil, false
	case <-ctx.Done():
		return nil, false
	}
}

// deliver writes one stdin frame, or applies the EOF policy to an empty
// one. Once the destination no longer takes input — closed by Finish or
// the session end (os.ErrClosed), nobody reading the pipe (EPIPE), or
// the terminal's slave side gone (EIO) — further input is discarded.
// Any other failure is returned as the session's end cause.
//
// Example: delivery.deliver(ctx, []byte("y\n")).
func (delivery *stdinDelivery) deliver(
	ctx context.Context,
	data []byte,
) error {
	switch {
	case delivery.inputGone:
		return nil
	case len(data) == 0:
		return delivery.deliverEOF()
	}
	_, err := delivery.dst.Write(data)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrClosed), errors.Is(err, syscall.EPIPE), errors.Is(err, syscall.EIO):
		logger.Debugf(ctx, "stdin no longer read: %v", err)
		delivery.inputGone = true
		return nil
	default:
		return fmt.Errorf("writing stdin: %w", err)
	}
}

// deliverEOF applies the EOF policy to the host's EOF frame.
//
// Example: a pipe's write end closes, so the command reads EOF.
func (delivery *stdinDelivery) deliverEOF() error {
	switch delivery.eofPolicy {
	case stdinEOFClose:
		delivery.inputGone = true
		return delivery.closeDestination()
	case stdinEOFIgnore:
		return nil
	default:
		return fmt.Errorf("stdin delivery: unknown EOF policy %d", delivery.eofPolicy)
	}
}

// Finish stops the delivery, closes its destination and waits for the
// loop to end. The close unblocks a pending pipe write; a pending
// terminal write ends only once the slave side is gone (EIO).
//
// Example: deferred by the runner once the command finished.
func (delivery *stdinDelivery) Finish() error {
	close(delivery.stop)
	err := delivery.closeDestination()
	<-delivery.done
	return err
}

// killProcessSessionOnEnd kills every process of process session sid
// when ctx ends, until the returned stop is called.
//
// Example: stop := killProcessSessionOnEnd(ctx, cmd.Process.Pid); cmd.Wait(); stop().
func killProcessSessionOnEnd(
	ctx context.Context,
	sid int,
) (stop func() bool) {
	return context.AfterFunc(ctx,
		// Kill the process session the host abandoned.
		//
		// Example: the host disconnects while `sleep 300 &` holds stdout.
		func() {
			if err := killProcessSession(sid); err != nil {
				logger.Warnf(ctx, "killing process session %d: %v", sid, err)
			}
		})
}

// execCommand builds the command for args, or a shell for none (as
// `adb shell` does: interactive on a terminal, reading stdin otherwise),
// as the leader of a new process session so killProcessSession reaches
// everything it starts, including job-controlled background jobs in
// their own groups.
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

// killProcessSession sends SIGKILL to every live process of process
// session sid, rescanning while a pass signals any new member, so a
// process forked during a pass is caught too; each pass's errors are
// collected and returned joined. The session ID stays a valid identity
// while any member lives: Linux keeps a pid reserved while any task uses
// it as its session ID.
//
// Example: killProcessSession(leader.Pid) when the host disconnects.
func killProcessSession(sid int) error {
	signalled := map[int]struct{}{}
	var errs []error
	for {
		found, err := killProcessSessionPass(sid, signalled)
		if err != nil {
			errs = append(errs, err)
		}
		if !found {
			return errors.Join(errs...)
		}
	}
}

// killProcessSessionPass scans /proc once, signalling members of process
// session sid not yet in signalled; it reports whether it signalled any.
//
// Example: one iteration of killProcessSession.
func killProcessSessionPass(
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
		st, err := readProcStat(pid)
		switch {
		case err == nil:
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ESRCH):
			continue // exited meanwhile
		default:
			errs = append(errs, err)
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

// procStat is the part of /proc/<pid>/stat killProcessSession needs.
//
// Example: procStat{State: 'S', Session: 42}.
type procStat struct {
	State   procState
	Session int
}

// readProcStat reads and parses /proc/<pid>/stat.
//
// Example: readProcStat(os.Getpid()).
func readProcStat(pid int) (procStat, error) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, fmt.Errorf("reading process %d: %w", pid, err)
	}
	st, err := parseProcStat(stat)
	if err != nil {
		return procStat{}, fmt.Errorf("process %d: %w", pid, err)
	}
	return st, nil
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
	return procStat{State: procState(fields[0][0]), Session: sid}, nil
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

// waitExitCode turns a process wait result into its exit code; a signal
// death maps to signalExitBase+signal as shells report it.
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
