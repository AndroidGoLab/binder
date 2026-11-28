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
// exactly one commandStreamExit (int32 big-endian exit status) or
// commandStreamError (message) frame, and closes the connection. Closing
// the connection from the host kills every process of the command's
// session.
const (
	// commandRequestMarker cannot be a legal request length (above maxMessageLen).
	commandRequestMarker uint32 = 0xfffffffd
	// maxCommandRequestLen bounds a command request payload.
	maxCommandRequestLen = 1024 * 1024
	// maxCommandFrameLen bounds one stream frame's data.
	maxCommandFrameLen = 1024 * 1024
	// commandFrameChunk is the read size for forwarding a stream.
	commandFrameChunk = 32 * 1024
	// stdinWindowFrames is how many stdin frames the host may have
	// unacknowledged; the daemon buffers exactly that many.
	stdinWindowFrames = 16

	// frameStreamOffset is the frame header's stream byte.
	frameStreamOffset = 0
	// frameLenOffset is the frame header's big-endian uint32 data length.
	frameLenOffset = 1
	// frameHeaderLen is the frame header's size.
	frameHeaderLen = frameLenOffset + 4

	// requestKindOffset is the request payload's CommandKind byte.
	requestKindOffset = 0
	// requestTTYOffset is the request payload's has-terminal byte.
	requestTTYOffset = 1
	// requestRowsOffset is the request payload's big-endian uint16 rows.
	requestRowsOffset = 2
	// requestColsOffset is the request payload's big-endian uint16 cols.
	requestColsOffset = 4
	// requestHeaderLen is the fixed request header before argc.
	requestHeaderLen = requestColsOffset + 2
	// requestArgcOffset is the request payload's big-endian uint32 argc.
	requestArgcOffset = requestHeaderLen
	// argLenPrefixLen is each argument's big-endian uint32 length prefix.
	argLenPrefixLen = 4
	// minCommandRequestLen is a request payload without arguments.
	minCommandRequestLen = requestArgcOffset + 4
	// exitStatusLen is a commandStreamExit frame's data length.
	exitStatusLen = 4
)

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
	// commandStreamExit carries the int32 exit status; it ends the session.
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
	// Stdin is forwarded until EOF; nil sends EOF at once.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// ExitCode is a remote command's exit status, or a shell command's
// result code.
//
// Example: 0 for success.
type ExitCode int32

// RunCommand runs req on the daemon at addr and streams its stdio until
// it exits. A stdin read blocked in Read outlives the call until that Read
// returns.
//
// Example: RunCommand(ctx, "10.0.0.2:7100", CommandRequest{Kind: CommandKindExec, Args: []string{"id"}}, stdio).
func RunCommand(
	ctx context.Context,
	addr string,
	req CommandRequest,
	stdio CommandStdio,
) (_ ExitCode, _err error) {
	logger.Tracef(ctx, "RunCommand(%s, %v)", addr, req.Args)
	defer func() { logger.Tracef(ctx, "/RunCommand: %v", _err) }()

	if err := req.validate(); err != nil {
		return 0, err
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
	session, endSession := context.WithCancel(ctx)
	defer endSession()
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
	window := make(chan struct{}, stdinWindowFrames)
	observability.Go(session,
		// Forward host input within the stdin window; the session ends
		// independently of it.
		//
		// Example: keystrokes of an interactive shell.
		func(session context.Context) {
			if err := forwardStdin(session, frames, window, stdio.Stdin); err != nil {
				logger.Debugf(session, "forwarding stdin: %v", err)
			}
		})

	code, err := readCommandOutput(conn, stdio, window)
	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return code, err
}

// readCommandOutput copies output frames into stdio, returning a stdin
// window credit per ack, until the final frame.
//
// Example: RunCommand's receive loop.
func readCommandOutput(
	r io.Reader,
	stdio CommandStdio,
	window chan struct{},
) (ExitCode, error) {
	for {
		stream, data, err := readCommandFrame(r)
		if err != nil {
			return 0, fmt.Errorf("reading command output: %w", err)
		}
		switch stream {
		case commandStreamStdout:
			if _, err := writerOrDiscard(stdio.Stdout).Write(data); err != nil {
				return 0, fmt.Errorf("writing stdout: %w", err)
			}
		case commandStreamStderr:
			if _, err := writerOrDiscard(stdio.Stderr).Write(data); err != nil {
				return 0, fmt.Errorf("writing stderr: %w", err)
			}
		case commandStreamStdinAck:
			select {
			case <-window:
			default:
				return 0, fmt.Errorf("stdin ack without an outstanding stdin frame")
			}
		case commandStreamExit:
			if len(data) != exitStatusLen {
				return 0, fmt.Errorf("invalid exit frame length %d", len(data))
			}
			return ExitCode(int32(binary.BigEndian.Uint32(data))), nil
		case commandStreamError:
			return 0, fmt.Errorf("daemon: %s", data)
		default:
			return 0, fmt.Errorf("unexpected command stream %d", stream)
		}
	}
}

// writerOrDiscard returns w, or io.Discard for nil.
//
// Example: a caller ignoring stderr passes nil.
func writerOrDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// forwardStdin sends r as stdin frames, then an empty EOF frame, taking
// one window credit per frame so at most stdinWindowFrames are
// unacknowledged; it stops when session ends.
//
// Example: forwardStdin(session, frames, window, os.Stdin).
func forwardStdin(
	session context.Context,
	frames *commandFrameWriter,
	window chan struct{},
	r io.Reader,
) error {
	send :=
		// Send one stdin frame once the window has a free credit.
		//
		// Example: send(buf[:n]) per read, send(nil) for EOF.
		func(data []byte) error {
			select {
			case window <- struct{}{}:
			case <-session.Done():
				return session.Err()
			}
			return frames.writeFrame(commandStreamStdin, data)
		}
	if r != nil {
		buf := make([]byte, commandFrameChunk)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				if werr := send(buf[:n]); werr != nil {
					return werr
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
		}
	}
	return send(nil)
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

// readCommandFrame reads one frame.
//
// Example: the daemon reading stdin frames.
func readCommandFrame(r io.Reader) (commandStream, []byte, error) {
	var header [frameHeaderLen]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[frameLenOffset:frameHeaderLen])
	if length > maxCommandFrameLen {
		return 0, nil, fmt.Errorf("command frame too large: %d bytes", length)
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
