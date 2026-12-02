//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/facebookincubator/go-belt/tool/logger"
)

// logcatTimeout bounds one finite logd exchange.
//
// Example: report a reader which fails to close its snapshot.
const logcatTimeout = 3 * time.Second

// logcatMaxEntries bounds the finite tail and retained presentation.
//
// Example: reject a limit that exceeds 10000 entries before contacting logd.
const logcatMaxEntries = 10000

// logcatBuffer names the Android buffers selected by default logcat.
//
// Example: buffer 3 prints the system divider.
type logcatBuffer uint32

// logcatBufferNames maps selected logger IDs to their divider names.
//
// Example: a crash entry prints `beginning of crash` once.
var logcatBufferNames = [...]string{"main", "", "", "system", "crash", "", "", "kernel"}

// logcatEntry holds one canonical Android text frame.
//
// Example: multiline messages retain the same tag on every rendered line.
type logcatEntry struct {
	buffer       logcatBuffer
	pid          int32
	tid          uint32
	when         time.Time
	priority     byte
	tag, message string
}

// logcatPacketReader reads one complete packet or a terminal error.
//
// Example: logd's SOCK_SEQPACKET reader reports truncation separately from EOF.
type logcatPacketReader interface {
	// ReadMsgUnix reads one packet and its flags.
	//
	// Example: MSG_TRUNC marks a packet too large for the supplied buffer.
	ReadMsgUnix(
		data []byte,
		oob []byte,
	) (int, int, int, *net.UnixAddr, error)
}

// readLocalLogcat opens the fixed local read-only logd endpoint and requests a snapshot.
//
// Example: a tag miss after 100 examined entries returns empty text with no error.
func readLocalLogcat(
	ctx context.Context,
	tail int,
	tag string,
) (_text string, _err error) {
	if tail < 1 || tail > logcatMaxEntries {
		return "", fmt.Errorf("lines must be between 1 and %d", logcatMaxEntries)
	}
	filter, err := newLogcatFilter(tag, os.Getenv("ANDROID_LOG_TAGS"))
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, logcatTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unixpacket", "/dev/socket/logdr")
	if err != nil {
		return "", fmt.Errorf("connect to logdr: %w", err)
	}
	// Release the request socket and preserve unexpected cleanup failures.
	//
	// Example: a read error still reaches the tool if closing also fails.
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			_err = errors.Join(_err, fmt.Errorf("close logdr: %w", err))
		}
	}()
	reader := conn.(*net.UnixConn)
	if err := reader.SetDeadline(deadline); err != nil {
		return "", fmt.Errorf("set logdr deadline: %w", err)
	}
	stop := context.AfterFunc(ctx,
		// Interrupt blocked socket I/O while leaving final close with the request.
		//
		// Example: client disconnect does not leave a pending logcat read.
		func() {
			if err := reader.SetDeadline(time.Now()); err != nil && !errors.Is(err, net.ErrClosed) {
				logger.Warnf(ctx, "interrupt logdr I/O: %v", err)
			}
		})
	defer stop()
	request := logcatDumpRequest(tail)
	n, err := io.WriteString(reader, request)
	if err != nil {
		return "", fmt.Errorf("request finite logdr snapshot: %w", err)
	}
	if n != len(request) {
		return "", io.ErrShortWrite
	}
	text, err := renderLogcatSnapshot(reader, tail, filter, os.Getenv("ANDROID_PRINTF_LOG"), time.Local, logcatRenderLimit)
	if cancelErr := ctx.Err(); cancelErr != nil && errors.Is(err, os.ErrDeadlineExceeded) {
		return text, cancelErr
	}
	return text, err
}

// logcatDumpRequest uses the same fixed default buffers as device-local clearing.
//
// Example: a finite dump requests main, system, crash, and kernel in that order.
func logcatDumpRequest(tail int) string {
	var request strings.Builder
	request.WriteString("dumpAndClose lids=")
	separator := ""
	for id, name := range logcatBufferNames {
		if name == "" {
			continue
		}
		fmt.Fprintf(&request, "%s%d", separator, id)
		separator = ","
	}
	fmt.Fprintf(&request, " tail=%d", tail)
	return request.String()
}

// logcatPayloadWarning marks recoverable text problems inside valid packet framing.
//
// Example: a too-short text payload is skipped but reported.
type logcatPayloadWarning string

// Error returns a bounded payload diagnostic.
//
// Example: a missing tag delimiter does not disclose packet contents.
func (w logcatPayloadWarning) Error() string { return string(w) }

// Unwrap reports that a payload warning has no underlying I/O error.
//
// Example: a malformed text body does not wrap a socket read failure.
func (logcatPayloadWarning) Unwrap() error { return nil }

// decodeLogcatEntry validates the envelope, then decodes bounded Android text.
//
// Example: a missing message NUL can be recovered after the tag delimiter.
func decodeLogcatEntry(packet []byte) (logcatEntry, error) {
	// header is the wire size of a logger_entry_v4 envelope.
	//
	// Example: priority starts at byte 28 of a valid packet.
	const header = 28
	if len(packet) < header {
		return logcatEntry{}, fmt.Errorf("short logdr frame: %d bytes", len(packet))
	}
	le := binary.LittleEndian
	if le.Uint16(packet[2:4]) != header || header+int(le.Uint16(packet[:2])) != len(packet) {
		return logcatEntry{}, fmt.Errorf("invalid logdr frame size: %d bytes", len(packet))
	}
	lid := logcatBuffer(le.Uint32(packet[20:24]))
	if lid >= logcatBuffer(len(logcatBufferNames)) || logcatBufferNames[lid] == "" {
		return logcatEntry{}, fmt.Errorf("unexpected log buffer %d", lid)
	}
	nanos := le.Uint32(packet[16:20])
	if nanos >= 1e9 {
		return logcatEntry{}, fmt.Errorf("invalid logdr nanoseconds %d", nanos)
	}
	payload := packet[header:]
	if len(payload) < 3 {
		return logcatEntry{}, logcatPayloadWarning("text entry too small")
	}
	tag, rest, ok := bytes.Cut(payload[1:], []byte{0})
	if !ok {
		return logcatEntry{}, logcatPayloadWarning("text entry has no tag delimiter")
	}
	message, _, ok := bytes.Cut(rest, []byte{0})
	if !ok {
		// Android treats the final byte of a truncated message as its NUL.
		message = rest[:max(0, len(rest)-1)]
	}
	return logcatEntry{buffer: lid, pid: int32(le.Uint32(packet[4:8])), tid: le.Uint32(packet[8:12]), when: time.Unix(int64(le.Uint32(packet[12:16])), int64(nanos)), priority: payload[0], tag: string(tag), message: string(message)}, nil
}

// renderLogcatSnapshot reads records in arrival order, bounded before filtering.
//
// Example: a clean EOF after a tag miss returns an empty string.
func renderLogcatSnapshot(
	reader logcatPacketReader,
	tail int,
	filter logcatFilter,
	format string,
	location *time.Location,
	limit int,
) (string, error) {
	output := logcatOutput{limit: limit}
	style, err := parseLogcatFormat(format, &output)
	if err != nil {
		return output.text(), err
	}
	var seen [len(logcatBufferNames)]bool
	var packet [5 * 1024]byte
	for received := 0; ; received++ {
		n, _, flags, _, err := reader.ReadMsgUnix(packet[:], nil)
		if flags&syscall.MSG_TRUNC != 0 {
			return output.text(), fmt.Errorf("truncated logdr packet after %d entries", received)
		}
		if n == 0 && errors.Is(err, io.EOF) {
			return output.text(), nil
		}
		if err != nil {
			return output.text(), fmt.Errorf("read logdr after %d entries: %w", received, err)
		}
		if received >= tail {
			return output.text(), fmt.Errorf("logdr exceeded requested tail of %d entries", tail)
		}
		entry, err := decodeLogcatEntry(packet[:n])
		var warning logcatPayloadWarning
		if errors.As(err, &warning) {
			if err := output.appendText("logcat: skipped ", string(warning), "\n"); err != nil {
				return output.text(), err
			}
			continue
		}
		if err != nil {
			return output.text(), err
		}
		if !filter.accepts(entry) {
			continue
		}
		var divider string
		if !seen[entry.buffer] {
			divider = "--------- beginning of " + logcatBufferNames[entry.buffer] + "\n"
		}
		if err := style.appendEntry(&output, divider, entry, location); err != nil {
			return output.text(), err
		}
		seen[entry.buffer] = true
	}
}
