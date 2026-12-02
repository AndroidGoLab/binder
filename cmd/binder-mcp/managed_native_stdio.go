//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/AndroidGoLab/binder/interop/gadb/runner"
)

const (
	// managedNativeDiagnosticLimit bounds the separate stderr stream from the remote peer.
	//
	// Example: repetitive diagnostics must not hide a missing protocol reply.
	managedNativeDiagnosticLimit = 16 << 10
	// managedNativeShellPrefix fixes the ADB service to shell v2 without a terminal.
	//
	// Example: remote stdout, stderr and the exit byte remain distinguishable.
	managedNativeShellPrefix = "shell,v2,raw:exec " + deviceNativeReadPath + " --mode "
)

// managedNativeChannel identifies a channel in the fixed shell v2 exchange.
//
// Example: stderr frames never enter the typed response.
type managedNativeChannel byte

const (
	// managedNativeInput carries the existing typed JSON stdin message.
	//
	// Example: a directory's literal path never becomes part of the service string.
	managedNativeInput managedNativeChannel = iota
	// managedNativeOutput carries only the typed device response.
	//
	// Example: a complete empty logcat result is still a JSON response.
	managedNativeOutput
	// managedNativeDiagnostic carries separate peer diagnostics.
	//
	// Example: peer warnings are not decoded as JSON.
	managedNativeDiagnostic
	// managedNativeExit records the terminal remote process status.
	//
	// Example: a syntactically valid reply followed by a nonzero exit is not success.
	managedNativeExit
	// managedNativeEOF closes device stdin without closing its output channels.
	//
	// Example: the existing typed device entrypoint reads through EOF.
	managedNativeEOF
)

// serveManagedNativeStdio executes one fixed typed exchange on the inherited admitted socket.
//
// Example: the host helper never dials, rediscovers a device, or falls back to adb.
func serveManagedNativeStdio(ctx context.Context) (_err error) {
	var operation [1]byte
	if _, err := io.ReadFull(os.Stdin, operation[:]); err != nil {
		return fmt.Errorf("reading managed native operation: %w", err)
	}
	var mode string
	var timeout time.Duration
	var limit int
	switch runner.NativeADBOperation(operation[0]) {
	case runner.NativeADBRead:
		mode, timeout, limit = modeNativeReadStdio, nativeReadTimeout, nativeReadResponseLimit
	case runner.NativeADBClear:
		mode, timeout, limit = modeNativeClearStdio, nativeClearTimeout, nativeReadRequestLimit
	default:
		return fmt.Errorf("invalid managed native operation %d", operation[0])
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, nativeReadRequestLimit+1))
	if err != nil {
		return fmt.Errorf("reading managed native stdin: %w", err)
	}
	if len(data) == 0 || len(data) > nativeReadRequestLimit {
		return fmt.Errorf("invalid managed native input length %d", len(data))
	}

	inherited := os.NewFile(runner.ManagedNativeFD, "selected-adb-exchange")
	conn, err := net.FileConn(inherited)
	closeErr := inherited.Close()
	if err != nil {
		return fmt.Errorf("opening inherited managed ADB exchange: %w", errors.Join(err, closeErr))
	}
	defer
	// Release the helper's only exchange even when it receives a bad or short reply.
	//
	// Example: overflow retires this socket, not the shared ADB server.
	func() { _err = errors.Join(_err, conn.Close()) }()
	if closeErr != nil {
		return closeErr
	}
	peer, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || peer == nil || !peer.AddrPort().Addr().IsLoopback() {
		return fmt.Errorf("managed native exchange is not a connected loopback TCP socket")
	}
	deadline := time.Now().Add(timeout)
	if requestDeadline, ok := ctx.Deadline(); ok && requestDeadline.Before(deadline) {
		deadline = requestDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	service := managedNativeShellPrefix + mode
	if _, err := fmt.Fprintf(conn, "%04x%s", len(service), service); err != nil {
		return fmt.Errorf("opening fixed native device entrypoint: %w", err)
	}
	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		return fmt.Errorf("reading fixed native device entrypoint status: %w", err)
	}
	if string(status[:]) != "OKAY" {
		return fmt.Errorf("fixed native device entrypoint refused or unsupported (status %q)", status)
	}
	if err := writeManagedNativeInput(conn, data); err != nil {
		return fmt.Errorf("writing managed native stdin: %w", err)
	}
	return readManagedNativeOutput(bufio.NewReader(conn), os.Stdout, os.Stderr, limit)
}

// writeManagedNativeInput sends one bounded stdin payload and explicit EOF.
//
// Example: the device reads the same typed payload as the independent attached route.
func writeManagedNativeInput(
	out io.Writer,
	data []byte,
) error {
	header := [5]byte{byte(managedNativeInput)}
	binary.LittleEndian.PutUint32(header[1:], uint32(len(data)))
	if _, err := out.Write(header[:]); err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		return err
	}
	eof := [5]byte{byte(managedNativeEOF)}
	_, err := out.Write(eof[:])
	return err
}

// readManagedNativeOutput demultiplexes bounded streams and requires one terminal status and EOF.
//
// Example: a partial response can never masquerade as an empty successful read or clear acknowledgement.
func readManagedNativeOutput(
	in io.Reader,
	out io.Writer,
	diagnostic io.Writer,
	outputLimit int,
) error {
	remainingOut := int64(outputLimit)
	remainingDiagnostic := int64(managedNativeDiagnosticLimit)
	var header [5]byte
	for {
		if _, err := io.ReadFull(in, header[:]); err != nil {
			return fmt.Errorf("managed native stream lost before complete exit status: %w", err)
		}
		size := int64(binary.LittleEndian.Uint32(header[1:]))
		switch managedNativeChannel(header[0]) {
		case managedNativeOutput:
			if size > remainingOut {
				return fmt.Errorf("managed native stdout exceeds %d bytes", outputLimit)
			}
			if _, err := io.CopyN(out, in, size); err != nil {
				return fmt.Errorf("reading managed native stdout: %w", err)
			}
			remainingOut -= size
		case managedNativeDiagnostic:
			if size > remainingDiagnostic {
				return fmt.Errorf("managed native stderr exceeds %d bytes", managedNativeDiagnosticLimit)
			}
			if _, err := io.CopyN(diagnostic, in, size); err != nil {
				return fmt.Errorf("reading managed native stderr: %w", err)
			}
			remainingDiagnostic -= size
		case managedNativeExit:
			if size != 1 {
				return fmt.Errorf("invalid managed native exit status size %d", size)
			}
			return readManagedNativeExit(in)
		default:
			return fmt.Errorf("unexpected managed native output channel %d", header[0])
		}
	}
}

// readManagedNativeExit accepts only a complete exit byte followed by stream EOF.
//
// Example: duplicate exit or trailing output fails the exchange.
func readManagedNativeExit(in io.Reader) error {
	var code [1]byte
	if _, err := io.ReadFull(in, code[:]); err != nil {
		return fmt.Errorf("reading managed native exit status: %w", err)
	}
	var trailing [1]byte
	switch _, err := io.ReadFull(in, trailing[:]); {
	case err == nil:
		return fmt.Errorf("unexpected managed native data after exit")
	case !errors.Is(err, io.EOF):
		return fmt.Errorf("reading managed native EOF after exit: %w", err)
	case code[0] != 0:
		return fmt.Errorf("managed native device exit status %d", code[0])
	default:
		return nil
	}
}
