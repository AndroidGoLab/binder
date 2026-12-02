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
	ReadMsgUnix(data, oob []byte) (int, int, int, *net.UnixAddr, error)
}

// readLocalLogcat opens the fixed local read-only logd endpoint and requests a snapshot.
//
// Example: a tag miss after 100 examined entries returns empty text with no error.
func readLocalLogcat(ctx context.Context, tail int, tag string) (string, error) {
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
	defer conn.Close()
	reader := conn.(*net.UnixConn)
	stop := context.AfterFunc(ctx,
		// Closing the socket interrupts a read when the MCP request is canceled.
		//
		// Example: client disconnect does not leave a pending logcat read.
		func() { _ = reader.Close() })
	defer stop()
	if err := reader.SetDeadline(deadline); err != nil {
		return "", fmt.Errorf("set logdr deadline: %w", err)
	}
	request := logcatDumpRequest(tail)
	n, err := io.WriteString(reader, request)
	if err != nil {
		return "", fmt.Errorf("request finite logdr snapshot: %w", err)
	}
	if n != len(request) {
		return "", io.ErrShortWrite
	}
	text, err := renderLogcatSnapshot(reader, tail, filter, os.Getenv("ANDROID_PRINTF_LOG"), time.Local)
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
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

// decodeLogcatEntry distinguishes a malformed envelope from a skipped non-text payload.
//
// Example: a truncated header is fatal, not an empty filtered snapshot.
func decodeLogcatEntry(packet []byte) (logcatEntry, bool, error) {
	const header = 28
	if len(packet) < header {
		return logcatEntry{}, false, fmt.Errorf("short logdr frame: %d bytes", len(packet))
	}
	le := binary.LittleEndian
	if le.Uint16(packet[2:4]) != header || header+int(le.Uint16(packet[:2])) != len(packet) {
		return logcatEntry{}, false, fmt.Errorf("invalid logdr frame size: %d bytes", len(packet))
	}
	lid := logcatBuffer(le.Uint32(packet[20:24]))
	if lid >= logcatBuffer(len(logcatBufferNames)) || logcatBufferNames[lid] == "" {
		return logcatEntry{}, false, fmt.Errorf("unexpected log buffer %d", lid)
	}
	nanos := le.Uint32(packet[16:20])
	if nanos >= 1e9 {
		return logcatEntry{}, false, fmt.Errorf("invalid logdr nanoseconds %d", nanos)
	}
	payload := packet[header:]
	if len(payload) < 3 {
		return logcatEntry{}, false, nil
	}
	tag, rest, ok := bytes.Cut(payload[1:], []byte{0})
	if !ok {
		return logcatEntry{}, false, nil
	}
	message, _, ok := bytes.Cut(rest, []byte{0})
	if !ok {
		return logcatEntry{}, false, nil
	}
	return logcatEntry{buffer: lid, pid: int32(le.Uint32(packet[4:8])), tid: le.Uint32(packet[8:12]), when: time.Unix(int64(le.Uint32(packet[12:16])), int64(nanos)), priority: payload[0], tag: string(tag), message: string(message)}, true, nil
}

// renderLogcatSnapshot reads records in arrival order, bounded before filtering.
//
// Example: a clean EOF after a tag miss returns an empty string.
func renderLogcatSnapshot(reader logcatPacketReader, tail int, filter logcatFilter, format string, location *time.Location) (string, error) {
	var output strings.Builder
	style := parseLogcatFormat(format, &output)
	var seen [len(logcatBufferNames)]bool
	var packet [5 * 1024]byte
	for received := 0; ; received++ {
		n, _, flags, _, err := reader.ReadMsgUnix(packet[:], nil)
		if flags&syscall.MSG_TRUNC != 0 {
			return "", fmt.Errorf("truncated logdr packet after %d entries", received)
		}
		if n == 0 && errors.Is(err, io.EOF) {
			return strings.TrimSpace(output.String()), nil
		}
		if err != nil {
			return "", fmt.Errorf("read logdr after %d entries: %w", received, err)
		}
		if received >= tail {
			return "", fmt.Errorf("logdr exceeded requested tail of %d entries", tail)
		}
		entry, valid, err := decodeLogcatEntry(packet[:n])
		if err != nil {
			return "", err
		}
		if !valid || !filter.accepts(entry) {
			continue
		}
		if !seen[entry.buffer] {
			seen[entry.buffer] = true
			fmt.Fprintf(&output, "--------- beginning of %s\n", logcatBufferNames[entry.buffer])
		}
		style.appendEntry(&output, entry, location)
	}
}
