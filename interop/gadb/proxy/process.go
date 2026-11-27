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

// A process session runs one process on the device and streams its stdio
// over a dedicated connection to the daemon's existing listener:
//
//	request:  [uint32 processRequestMarker][uint32 payload_len][payload]
//	payload:  [uint8 kind][uint8 has_tty][uint16 rows][uint16 cols]
//	          [uint32 argc] argc × ([uint32 len][utf-8 bytes])
//	frames:   [uint8 processStream][uint32 len][data], both directions
//
// The host sends processStreamStdin frames, a zero-length one meaning EOF.
// The daemon sends processStreamStdout/Stderr frames, then exactly one
// processStreamExit (int32 big-endian exit code) or processStreamError
// (message) frame, and closes the connection. Closing the connection
// from the host kills the process.
const (
	// processRequestMarker cannot be a legal request length (above maxMessageLen).
	processRequestMarker uint32 = 0xfffffffd
	// maxProcessRequestLen bounds a process request payload.
	maxProcessRequestLen = 1024 * 1024
	// maxProcessFrameLen bounds one stream frame.
	maxProcessFrameLen = 1024 * 1024
	// processFrameChunk is the read size for forwarding a stream.
	processFrameChunk = 32 * 1024
)

// ProcessKind selects what a process session runs.
//
// Example: ProcessKindExec runs `id` as the daemon's user.
type ProcessKind uint8

const (
	// ProcessKindExec runs Args as a program (PATH lookup); empty Args runs
	// an interactive shell.
	ProcessKindExec ProcessKind = iota + 1
	// ProcessKindShellCommand sends SHELL_COMMAND_TRANSACTION to the
	// service named Args[0] with Args[1:], as `cmd` does.
	ProcessKindShellCommand
)

// WindowSize is a terminal size in character cells.
//
// Example: WindowSize{Rows: 24, Cols: 80}.
type WindowSize struct {
	Rows uint16
	Cols uint16
}

// ProcessRequest describes one process session.
//
// Example: ProcessRequest{Kind: ProcessKindShellCommand, Args: []string{"thermalservice", "reset"}}.
type ProcessRequest struct {
	Kind ProcessKind
	Args []string
	// TTY, when set, runs an exec process on a pseudo-terminal of this size.
	TTY *WindowSize
}

// validate rejects requests the daemon cannot run.
//
// Example: a shell command without a service name is rejected.
func (r ProcessRequest) validate() error {
	switch r.Kind {
	case ProcessKindExec:
		return nil
	case ProcessKindShellCommand:
		if len(r.Args) == 0 || r.Args[0] == "" {
			return fmt.Errorf("shell command needs a service name")
		}
		if r.TTY != nil {
			return fmt.Errorf("shell command cannot run on a terminal")
		}
		return nil
	default:
		return fmt.Errorf("unknown process kind %d", r.Kind)
	}
}

// processStream identifies a frame's stream.
//
// Example: processStreamStdout carries the process's output.
type processStream uint8

const (
	// processStreamStdin carries host input; empty data is EOF.
	processStreamStdin processStream = iota + 1
	// processStreamStdout carries process output.
	processStreamStdout
	// processStreamStderr carries process error output.
	processStreamStderr
	// processStreamExit carries the int32 exit code; it ends the session.
	processStreamExit
	// processStreamError carries a failure message; it ends the session.
	processStreamError
)

// ProcessStdio is the host's side of a remote process's streams.
//
// Example: ProcessStdio{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}.
type ProcessStdio struct {
	// Stdin is forwarded until EOF; nil sends EOF at once.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// ExitCode is a remote process's exit status, or a shell command's
// result code.
//
// Example: 0 for success.
type ExitCode int32

// RunProcess runs req on the daemon at addr and streams its stdio until
// it exits. A stdin copy blocked in Read outlives the call until that Read
// returns.
//
// Example: RunProcess(ctx, "10.0.0.2:7100", ProcessRequest{Kind: ProcessKindExec, Args: []string{"id"}}, stdio).
func RunProcess(
	ctx context.Context,
	addr string,
	req ProcessRequest,
	stdio ProcessStdio,
) (_ ExitCode, _err error) {
	logger.Tracef(ctx, "RunProcess(%s, %v)", addr, req.Args)
	defer func() { logger.Tracef(ctx, "/RunProcess: %v", _err) }()

	if err := req.validate(); err != nil {
		return 0, err
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, fmt.Errorf("connecting to daemon at %s: %w", addr, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if err := writeProcessRequest(conn, req); err != nil {
		return 0, err
	}
	frames := &processFrameWriter{w: conn}
	observability.Go(ctx,
		// Forward host input; the session ends independently of it.
		//
		// Example: keystrokes of an interactive shell.
		func(ctx context.Context) {
			if err := forwardStream(frames, processStreamStdin, stdio.Stdin); err != nil {
				logger.Debugf(ctx, "forwarding stdin: %v", err)
			}
		})

	code, err := readProcessOutput(conn, stdio)
	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return code, err
}

// readProcessOutput copies output frames into stdio until the final frame.
//
// Example: RunProcess's receive loop.
func readProcessOutput(
	r io.Reader,
	stdio ProcessStdio,
) (ExitCode, error) {
	for {
		stream, data, err := readProcessFrame(r)
		if err != nil {
			return 0, fmt.Errorf("reading process output: %w", err)
		}
		switch stream {
		case processStreamStdout:
			if _, err := writerOrDiscard(stdio.Stdout).Write(data); err != nil {
				return 0, fmt.Errorf("writing stdout: %w", err)
			}
		case processStreamStderr:
			if _, err := writerOrDiscard(stdio.Stderr).Write(data); err != nil {
				return 0, fmt.Errorf("writing stderr: %w", err)
			}
		case processStreamExit:
			if len(data) != 4 {
				return 0, fmt.Errorf("invalid exit frame length %d", len(data))
			}
			return ExitCode(int32(binary.BigEndian.Uint32(data))), nil
		case processStreamError:
			return 0, fmt.Errorf("daemon: %s", data)
		default:
			return 0, fmt.Errorf("unexpected process stream %d", stream)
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

// forwardStream sends r as frames of stream, then an empty EOF frame.
//
// Example: forwardStream(frames, processStreamStdin, os.Stdin).
func forwardStream(
	frames *processFrameWriter,
	stream processStream,
	r io.Reader,
) error {
	if r != nil {
		buf := make([]byte, processFrameChunk)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				if werr := frames.writeFrame(stream, buf[:n]); werr != nil {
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
	return frames.writeFrame(stream, nil)
}

// processFrameWriter serializes frames from concurrent streams.
//
// Example: stdout and stderr copiers share one connection.
type processFrameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// writeFrame sends one frame atomically.
//
// Example: frames.writeFrame(processStreamStdout, data).
func (f *processFrameWriter) writeFrame(
	stream processStream,
	data []byte,
) error {
	frame := make([]byte, 5+len(data))
	frame[0] = byte(stream)
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(data)))
	copy(frame[5:], data)

	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.w.Write(frame); err != nil {
		return fmt.Errorf("writing process frame: %w", err)
	}
	return nil
}

// processStreamWriter is an io.Writer sending each write as one frame.
//
// Example: exec.Cmd.Stdout = processStreamWriter{frames, processStreamStdout}.
type processStreamWriter struct {
	frames *processFrameWriter
	stream processStream
}

// Write sends p as frames no larger than maxProcessFrameLen.
//
// Example: a process writing its output.
func (w processStreamWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := min(len(p), maxProcessFrameLen)
		if err := w.frames.writeFrame(w.stream, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// readProcessFrame reads one frame.
//
// Example: the daemon reading stdin frames.
func readProcessFrame(r io.Reader) (processStream, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[1:5])
	if length > maxProcessFrameLen {
		return 0, nil, fmt.Errorf("process frame too large: %d bytes", length)
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return 0, nil, err
	}
	return processStream(header[0]), data, nil
}

// writeProcessRequest sends the marker and the encoded request.
//
// Example: the first bytes RunProcess writes.
func writeProcessRequest(
	w io.Writer,
	req ProcessRequest,
) error {
	payload := []byte{byte(req.Kind), 0, 0, 0, 0, 0}
	if req.TTY != nil {
		payload[1] = 1
		binary.BigEndian.PutUint16(payload[2:4], req.TTY.Rows)
		binary.BigEndian.PutUint16(payload[4:6], req.TTY.Cols)
	}
	payload = binary.BigEndian.AppendUint32(payload, uint32(len(req.Args)))
	for _, arg := range req.Args {
		payload = binary.BigEndian.AppendUint32(payload, uint32(len(arg)))
		payload = append(payload, arg...)
	}
	if len(payload) > maxProcessRequestLen {
		return fmt.Errorf("process request too large: %d bytes", len(payload))
	}

	frame := binary.BigEndian.AppendUint32(nil, processRequestMarker)
	frame = binary.BigEndian.AppendUint32(frame, uint32(len(payload)))
	frame = append(frame, payload...)
	if _, err := w.Write(frame); err != nil {
		return fmt.Errorf("writing process request: %w", err)
	}
	return nil
}

// readProcessRequest reads a request after its marker.
//
// Example: the daemon decoding a process session.
func readProcessRequest(r io.Reader) (ProcessRequest, error) {
	var length uint32
	if err := binary.Read(r, binary.BigEndian, &length); err != nil {
		return ProcessRequest{}, fmt.Errorf("reading process request length: %w", err)
	}
	if length < 10 || length > maxProcessRequestLen {
		return ProcessRequest{}, fmt.Errorf("invalid process request length %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return ProcessRequest{}, fmt.Errorf("reading process request: %w", err)
	}

	req := ProcessRequest{Kind: ProcessKind(payload[0])}
	switch payload[1] {
	case 0:
	case 1:
		req.TTY = &WindowSize{
			Rows: binary.BigEndian.Uint16(payload[2:4]),
			Cols: binary.BigEndian.Uint16(payload[4:6]),
		}
	default:
		return ProcessRequest{}, fmt.Errorf("invalid tty flag %d", payload[1])
	}
	argc := binary.BigEndian.Uint32(payload[6:10])
	rest := payload[10:]
	for i := uint32(0); i < argc; i++ {
		if len(rest) < 4 {
			return ProcessRequest{}, fmt.Errorf("truncated argument %d", i)
		}
		n := binary.BigEndian.Uint32(rest[:4])
		if uint32(len(rest)-4) < n {
			return ProcessRequest{}, fmt.Errorf("truncated argument %d", i)
		}
		req.Args = append(req.Args, string(rest[4:4+n]))
		rest = rest[4+n:]
	}
	if len(rest) != 0 {
		return ProcessRequest{}, fmt.Errorf("%d trailing bytes in process request", len(rest))
	}
	return req, req.validate()
}
