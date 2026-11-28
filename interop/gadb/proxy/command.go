package proxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/xaionaro-go/observability"
)

// A command session runs one command on the device and streams its stdio
// over a dedicated connection to the daemon's existing listener:
//
//	request:  [uint32 commandRequestMarker][uint32 payload_len][payload]
//	payload:  [uint8 kind][uint8 has_tty][uint16 rows][uint16 cols]
//	          [uint32 argc] argc × ([uint32 len][utf-8 bytes])
//	frames:   [uint8 commandStream][uint32 len][data], both directions
//
// The host sends commandStreamStdin frames, a zero-length one meaning
// EOF, keeping at most stdinWindowFrames of them unacknowledged; the
// daemon answers each with an empty commandStreamStdinAck once it has
// delivered it. The daemon sends commandStreamStdout/Stderr frames, then
// exactly one commandStreamExit (int32 big-endian exit code) or
// commandStreamError (message) frame, and closes the connection. Closing
// the connection from the host kills every process of the command's
// process session; a `_CMD` service, which runs in its own process, is
// instead given EOF on its stdin and has its remaining output drained
// and discarded, so its binder call can finish.
const (
	// commandRequestMarker opens a command session; it cannot be a legal
	// request length (above maxMessageLen).
	//
	// Example: the first four bytes RunCommand sends.
	commandRequestMarker uint32 = 0xfffffffd
	// maxCommandRequestLen bounds a command request payload.
	//
	// Example: a 2 MiB argument list is rejected.
	maxCommandRequestLen = 1024 * 1024
	// maxCommandFrameLen bounds one stream frame's data.
	//
	// Example: a 4 MiB output write goes out as four frames.
	maxCommandFrameLen = 1024 * 1024
	// commandFrameChunk is the read size for forwarding a stream.
	//
	// Example: each stdin read fills at most 32 KiB.
	commandFrameChunk = 32 * 1024
	// stdinWindowFrames is how many stdin frames the host may have
	// unacknowledged; the daemon buffers exactly that many.
	//
	// Example: the 17th frame waits for an ack.
	stdinWindowFrames = 16

	// frameStreamOffset is the frame header's stream byte.
	//
	// Example: frame[frameStreamOffset] == byte(commandStreamStdout).
	frameStreamOffset = 0
	// frameLenOffset is the frame header's big-endian uint32 data length.
	//
	// Example: binary.BigEndian.Uint32(frame[frameLenOffset:frameHeaderLen]).
	frameLenOffset = 1
	// frameHeaderLen is the frame header's size.
	//
	// Example: an ack frame is exactly frameHeaderLen bytes.
	frameHeaderLen = frameLenOffset + 4

	// requestKindOffset is the request payload's CommandKind byte.
	//
	// Example: payload[requestKindOffset] == byte(CommandKindExec).
	requestKindOffset = 0
	// requestTTYOffset is the request payload's has-terminal byte.
	//
	// Example: 1 for an interactive shell.
	requestTTYOffset = 1
	// requestRowsOffset is the request payload's big-endian uint16 rows.
	//
	// Example: 24.
	requestRowsOffset = 2
	// requestColsOffset is the request payload's big-endian uint16 cols.
	//
	// Example: 80.
	requestColsOffset = 4
	// requestHeaderLen is the fixed request header before argc.
	//
	// Example: kind, tty flag, rows and cols take 6 bytes.
	requestHeaderLen = requestColsOffset + 2
	// requestArgcOffset is the request payload's big-endian uint32 argc.
	//
	// Example: 1 for `id`.
	requestArgcOffset = requestHeaderLen
	// argLenPrefixLen is each argument's big-endian uint32 length prefix.
	//
	// Example: "id" is encoded as 00 00 00 02 'i' 'd'.
	argLenPrefixLen = 4
	// minCommandRequestLen is a request payload without arguments.
	//
	// Example: an interactive shell request is exactly this long.
	minCommandRequestLen = requestArgcOffset + 4
	// exitCodeLen is a commandStreamExit frame's data length.
	//
	// Example: 00 00 00 03 for exit code 3.
	exitCodeLen = 4
)

// errCommandFrameTooLarge marks a frame above maxCommandFrameLen.
//
// Example: errors.Is(err, errCommandFrameTooLarge) after readCommandFrame.
var errCommandFrameTooLarge = errors.New("command frame too large")

// errReadingStdin marks a failure to read the host's stdin, which ends
// the session.
//
// Example: errors.Is(err, errReadingStdin) for a broken terminal.
var errReadingStdin = errors.New("reading stdin")

// CommandKind selects what a command session runs.
//
// Example: CommandKindExec runs `id` as the daemon's user.
type CommandKind uint8

const (
	// CommandKindExec runs Args as a program (PATH lookup); empty Args runs
	// a shell.
	//
	// Example: CommandRequest{Kind: CommandKindExec, Args: []string{"id"}}.
	CommandKindExec CommandKind = iota + 1
	// CommandKindShellCommand sends SHELL_COMMAND_TRANSACTION to the
	// service named Args[0] with Args[1:], as `cmd` does.
	//
	// Example: CommandRequest{Kind: CommandKindShellCommand, Args: []string{"thermalservice", "reset"}}.
	CommandKindShellCommand
)

// WindowSize is a terminal size in character cells.
//
// Example: WindowSize{Rows: 24, Cols: 80}.
type WindowSize struct {
	Rows uint16
	Cols uint16
}

// CommandRequest describes one command session.
//
// Example: CommandRequest{Kind: CommandKindShellCommand, Args: []string{"thermalservice", "reset"}}.
type CommandRequest struct {
	Kind CommandKind
	Args []string
	// TTY, when set, runs an exec command on a pseudo-terminal of this size.
	TTY *WindowSize
}

// validate rejects requests the daemon cannot run.
//
// Example: a shell command without a service name is rejected.
func (r CommandRequest) validate() error {
	switch r.Kind {
	case CommandKindExec:
		return nil
	case CommandKindShellCommand:
		if len(r.Args) == 0 || r.Args[0] == "" {
			return fmt.Errorf("shell command needs a service name")
		}
		if r.TTY != nil {
			return fmt.Errorf("shell command cannot run on a terminal")
		}
		return nil
	default:
		return fmt.Errorf("unknown command kind %d", r.Kind)
	}
}

// commandStream identifies a frame's stream.
//
// Example: commandStreamStdout carries the command's output.
type commandStream uint8

const (
	// commandStreamStdin carries host input; empty data is EOF.
	//
	// Example: keystrokes of an interactive shell.
	commandStreamStdin commandStream = iota + 1
	// commandStreamStdout carries command output.
	//
	// Example: the output of `id`.
	commandStreamStdout
	// commandStreamStderr carries command error output.
	//
	// Example: "Unknown command: headroom".
	commandStreamStderr
	// commandStreamExit carries the int32 exit code; it ends the session.
	//
	// Example: 0 after `true`.
	commandStreamExit
	// commandStreamError carries a failure message; it ends the session.
	//
	// Example: "service \"nope\" not found".
	commandStreamError
	// commandStreamStdinAck acknowledges one delivered stdin frame.
	//
	// Example: the daemon returns one credit of the host's stdin window.
	commandStreamStdinAck
)

// CommandStdio is the host's side of a remote command's streams.
//
// Example: CommandStdio{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}.
type CommandStdio struct {
	// Stdin is forwarded until EOF; nil sends EOF at once. A read error
	// other than io.EOF ends the session (see RunCommand).
	Stdin io.Reader
	// Stdout and Stderr receive the command's output; both are required
	// (io.Discard drops a stream).
	Stdout io.Writer
	Stderr io.Writer
}

// ExitCode is a remote command's exit code, or a shell command's
// result code.
//
// Example: 0 for success.
type ExitCode int32

// RunCommand runs req on the daemon at addr and streams its stdio until
// it exits. A failure to read stdio.Stdin (other than io.EOF) ends the
// session as a host disconnect does (see the protocol above) and
// RunCommand returns it. A stdin read blocked in Read outlives the call
// until that Read returns.
//
// Example: RunCommand(ctx, "10.0.0.2:7100", CommandRequest{Kind: CommandKindExec, Args: []string{"id"}}, stdio).
func RunCommand(
	ctx context.Context,
	addr string,
	req CommandRequest,
	stdio CommandStdio,
) (_ ExitCode, _err error) {
	logger.Tracef(ctx, "RunCommand(%s, %v)", addr, req.Args)
	defer
	// Trace the result.
	//
	// Example: "/RunCommand: <nil>".
	func() { logger.Tracef(ctx, "/RunCommand: %v", _err) }()

	if err := req.validate(); err != nil {
		return 0, err
	}
	if stdio.Stdout == nil || stdio.Stderr == nil {
		return 0, fmt.Errorf("command stdout and stderr writers are required (use io.Discard to drop output)")
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, fmt.Errorf("connecting to daemon at %s: %w", addr, err)
	}
	defer
	// Close the session's connection, keeping a close failure.
	//
	// Example: the daemon kills the command when this closes early.
	func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			_err = errors.Join(_err, fmt.Errorf("closing connection: %w", err))
		}
	}()
	session, endSession := context.WithCancelCause(ctx)
	defer endSession(nil)
	stop := context.AfterFunc(session,
		// Unblock the reader and the stdin forwarder when the session ends.
		//
		// Example: the caller cancels ctx during an interactive shell.
		func() {
			if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				logger.Debugf(ctx, "closing connection: %v", err)
			}
		})
	defer stop()

	if err := writeCommandRequest(conn, req); err != nil {
		return 0, err
	}
	frames := &commandFrameWriter{w: conn}
	window := newStdinWindow()
	observability.Go(session,
		// Forward host input within the stdin window; a stdin failure
		// ends the session with that cause.
		//
		// Example: keystrokes of an interactive shell.
		func(session context.Context) {
			endOnStdinFailure(session, endSession, forwardStdin(session, frames, window, stdio.Stdin))
		})

	code, err := readCommandOutput(conn, stdio, window)
	switch {
	case err == nil:
		return code, nil
	case errors.Is(err, net.ErrClosed) && session.Err() != nil:
		// Our own AfterFunc closed the connection: ctx ended (the cause
		// is then ctx's error) or the stdin forwarder ended the session.
		return 0, context.Cause(session)
	default:
		return 0, errors.Join(err, ctx.Err())
	}
}

// endOnStdinFailure classifies the stdin forwarder's result: a failure to
// read stdio.Stdin ends the session with that cause, as a host disconnect
// would; a stop caused by the session ending, or a connection write
// failure on a live session (the output reader then gets the exit frame
// already sent, or the same connection fault), is only logged; anything
// else ends the session.
//
// Example: a stdin Read fails with EIO: RunCommand returns that error.
func endOnStdinFailure(
	session context.Context,
	endSession context.CancelCauseFunc,
	err error,
) {
	switch {
	case err == nil:
	case errors.Is(err, errReadingStdin):
		endSession(err)
	case session.Err() != nil:
		logger.Debugf(session, "forwarding stdin stopped with the session: %v", err)
	case errors.As(err, new(*net.OpError)):
		logger.Debugf(session, "forwarding stdin: connection write failed: %v", err)
	default:
		endSession(fmt.Errorf("forwarding stdin: %w", err))
	}
}

// stdinWindow holds the credits for unacknowledged stdin frames: a
// frame takes one, an ack gives it back.
//
// Example: window := newStdinWindow(); window.take(ctx); …; window.give().
type stdinWindow chan struct{}

// newStdinWindow returns a window with stdinWindowFrames free credits.
//
// Example: one per RunCommand.
func newStdinWindow() stdinWindow {
	return make(stdinWindow, stdinWindowFrames)
}

// take waits for a free credit, or for ctx to end.
//
// Example: before each stdin frame, including EOF.
func (w stdinWindow) take(ctx context.Context) error {
	select {
	case w <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// give returns a credit for an ack; an ack with no outstanding frame is
// a protocol error.
//
// Example: per commandStreamStdinAck frame.
func (w stdinWindow) give() error {
	select {
	case <-w:
		return nil
	default:
		return fmt.Errorf("stdin ack without an outstanding stdin frame")
	}
}

// readCommandOutput copies output frames into stdio, returning a stdin
// window credit per ack, until the final frame.
//
// Example: RunCommand's receive loop.
func readCommandOutput(
	r io.Reader,
	stdio CommandStdio,
	window stdinWindow,
) (ExitCode, error) {
	for {
		stream, data, err := readCommandFrame(r)
		if err != nil {
			return 0, fmt.Errorf("reading command output: %w", err)
		}
		code, final, err := applyOutputFrame(stream, data, stdio, window)
		if err != nil || final {
			return code, err
		}
	}
}

// applyOutputFrame applies one daemon frame; final is true only for the
// exit frame, and a returned error also ends the session.
//
// Example: a stdout frame is written to stdio.Stdout and is not final.
func applyOutputFrame(
	stream commandStream,
	data []byte,
	stdio CommandStdio,
	window stdinWindow,
) (_ ExitCode, final bool, _ error) {
	switch stream {
	case commandStreamStdout:
		if _, err := stdio.Stdout.Write(data); err != nil {
			return 0, false, fmt.Errorf("writing stdout: %w", err)
		}
		return 0, false, nil
	case commandStreamStderr:
		if _, err := stdio.Stderr.Write(data); err != nil {
			return 0, false, fmt.Errorf("writing stderr: %w", err)
		}
		return 0, false, nil
	case commandStreamStdinAck:
		return 0, false, window.give()
	case commandStreamExit:
		if len(data) != exitCodeLen {
			return 0, false, fmt.Errorf("invalid exit frame length %d", len(data))
		}
		return ExitCode(int32(binary.BigEndian.Uint32(data))), true, nil
	case commandStreamError:
		return 0, false, fmt.Errorf("daemon: %s", data)
	default:
		return 0, false, fmt.Errorf("unexpected command stream %d", stream)
	}
}

// forwardStdin sends r as stdin frames, then an empty EOF frame, each
// taking a window credit so at most stdinWindowFrames are
// unacknowledged; it stops when session ends.
//
// Example: forwardStdin(session, frames, window, os.Stdin).
func forwardStdin(
	session context.Context,
	frames *commandFrameWriter,
	window stdinWindow,
	r io.Reader,
) error {
	if r != nil {
		if err := forwardStdinData(session, frames, window, r); err != nil {
			return err
		}
	}
	return sendStdinFrame(session, frames, window, nil)
}

// forwardStdinData sends r's data as stdin frames until EOF.
//
// Example: forwardStdin's body before the EOF frame.
func forwardStdinData(
	session context.Context,
	frames *commandFrameWriter,
	window stdinWindow,
	r io.Reader,
) error {
	buf := make([]byte, commandFrameChunk)
	for {
		n, err := r.Read(buf)
		if werr := sendStdinData(session, frames, window, buf[:n]); werr != nil {
			return werr
		}
		switch {
		case err == nil:
		case errors.Is(err, io.EOF):
			return nil
		default:
			return fmt.Errorf("%w: %w", errReadingStdin, err)
		}
	}
}

// sendStdinData sends one read's data as a stdin frame; an empty read
// sends nothing, since an empty frame means EOF.
//
// Example: sendStdinData(session, frames, window, buf[:n]) per read.
func sendStdinData(
	session context.Context,
	frames *commandFrameWriter,
	window stdinWindow,
	data []byte,
) error {
	if len(data) == 0 {
		return nil
	}
	return sendStdinFrame(session, frames, window, data)
}

// sendStdinFrame takes a window credit, then sends one stdin frame;
// empty data is the EOF frame.
//
// Example: sendStdinFrame(session, frames, window, nil) for EOF.
func sendStdinFrame(
	session context.Context,
	frames *commandFrameWriter,
	window stdinWindow,
	data []byte,
) error {
	if err := window.take(session); err != nil {
		return err
	}
	return frames.writeFrame(commandStreamStdin, data)
}

// commandFrameWriter serializes frames from concurrent streams.
//
// Example: stdout and stderr copiers share one connection.
type commandFrameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// writeFrame sends one frame atomically.
//
// Example: frames.writeFrame(commandStreamStdout, data).
func (f *commandFrameWriter) writeFrame(
	stream commandStream,
	data []byte,
) error {
	frame := make([]byte, frameHeaderLen+len(data))
	frame[frameStreamOffset] = byte(stream)
	binary.BigEndian.PutUint32(frame[frameLenOffset:frameHeaderLen], uint32(len(data)))
	copy(frame[frameHeaderLen:], data)

	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.w.Write(frame); err != nil {
		return fmt.Errorf("writing command frame: %w", err)
	}
	return nil
}

// commandStreamWriter is an io.Writer sending each write as frames.
//
// Example: exec.Cmd.Stdout = commandStreamWriter{frames, commandStreamStdout}.
type commandStreamWriter struct {
	frames *commandFrameWriter
	stream commandStream
}

// Write sends p as frames no larger than maxCommandFrameLen.
//
// Example: a command writing its output.
func (w commandStreamWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := min(len(p), maxCommandFrameLen)
		if err := w.frames.writeFrame(w.stream, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// readCommandFrame reads one frame; a frame above maxCommandFrameLen is
// errCommandFrameTooLarge.
//
// Example: the daemon reading stdin frames.
func readCommandFrame(r io.Reader) (commandStream, []byte, error) {
	var header [frameHeaderLen]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[frameLenOffset:frameHeaderLen])
	if length > maxCommandFrameLen {
		return 0, nil, fmt.Errorf("%w: %d bytes", errCommandFrameTooLarge, length)
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, nil, err
	}
	return commandStream(header[frameStreamOffset]), data, nil
}

// writeCommandRequest sends the marker and the encoded request.
//
// Example: the first bytes RunCommand writes.
func writeCommandRequest(
	w io.Writer,
	req CommandRequest,
) error {
	payload := make([]byte, requestHeaderLen, minCommandRequestLen)
	payload[requestKindOffset] = byte(req.Kind)
	if req.TTY != nil {
		payload[requestTTYOffset] = 1
		binary.BigEndian.PutUint16(payload[requestRowsOffset:], req.TTY.Rows)
		binary.BigEndian.PutUint16(payload[requestColsOffset:], req.TTY.Cols)
	}
	payload = binary.BigEndian.AppendUint32(payload, uint32(len(req.Args)))
	for _, arg := range req.Args {
		payload = binary.BigEndian.AppendUint32(payload, uint32(len(arg)))
		payload = append(payload, arg...)
	}
	if len(payload) > maxCommandRequestLen {
		return fmt.Errorf("command request too large: %d bytes", len(payload))
	}

	frame := binary.BigEndian.AppendUint32(nil, commandRequestMarker)
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(payload)))
	frame = append(frame, payload...)
	if _, err := w.Write(frame); err != nil {
		return fmt.Errorf("writing command request: %w", err)
	}
	return nil
}

// readCommandRequest reads a request after its marker.
//
// Example: the daemon decoding a command session.
func readCommandRequest(r io.Reader) (CommandRequest, error) {
	var length uint32
	if err := binary.Read(r, binary.BigEndian, &length); err != nil {
		return CommandRequest{}, fmt.Errorf("reading command request length: %w", err)
	}
	if length < minCommandRequestLen || length > maxCommandRequestLen {
		return CommandRequest{}, fmt.Errorf("invalid command request length %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return CommandRequest{}, fmt.Errorf("reading command request: %w", err)
	}

	req := CommandRequest{Kind: CommandKind(payload[requestKindOffset])}
	switch payload[requestTTYOffset] {
	case 0:
	case 1:
		req.TTY = &WindowSize{
			Rows: binary.BigEndian.Uint16(payload[requestRowsOffset:]),
			Cols: binary.BigEndian.Uint16(payload[requestColsOffset:]),
		}
	default:
		return CommandRequest{}, fmt.Errorf("invalid tty flag %d", payload[requestTTYOffset])
	}
	argc := binary.BigEndian.Uint32(payload[requestArgcOffset:])
	rest := payload[minCommandRequestLen:]
	for i := uint32(0); i < argc; i++ {
		if len(rest) < argLenPrefixLen {
			return CommandRequest{}, fmt.Errorf("truncated argument %d", i)
		}
		n := binary.BigEndian.Uint32(rest[:argLenPrefixLen])
		rest = rest[argLenPrefixLen:]
		if uint32(len(rest)) < n {
			return CommandRequest{}, fmt.Errorf("truncated argument %d", i)
		}
		req.Args = append(req.Args, string(rest[:n]))
		rest = rest[n:]
	}
	if len(rest) != 0 {
		return CommandRequest{}, fmt.Errorf("%d trailing bytes in command request", len(rest))
	}
	return req, req.validate()
}
