package runner

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/electricbubble/gadb"
)

const (
	// nativeADBHandshakeTimeout bounds a connection and its transport admission.
	//
	// Example: a silent server cannot block creation of a native binding indefinitely.
	nativeADBHandshakeTimeout = 2 * time.Second
	// nativeADBSelectPrefix asks for a literal transport and its server-assigned identity.
	//
	// Example: a USB serial and a network serial use the same request shape.
	nativeADBSelectPrefix = "host:tport:serial:"
)

// nativeADBBinding owns one continuity socket and records the selected transport.
//
// Example: native requests reuse the managed device selection, never rediscover it.
type nativeADBBinding struct {
	endpoint netip.AddrPort
	serial   string
	id       uint64
	anchor   atomic.Pointer[net.TCPConn]
	err      error
}

// close detaches and closes the exact continuity socket, if one was acquired.
//
// Example: repeated owner release cannot close any newer connection.
func (b *nativeADBBinding) close() error {
	if anchor := b.anchor.Swap(nil); anchor != nil {
		return anchor.Close()
	}
	return nil
}

// MCPNativeRead borrows the selected device for the fixed MCP read stdio operation.
//
// Example: a log reader borrows neither shutdown nor clear authority.
type MCPNativeRead struct {
	binding *nativeADBBinding
}

// Serial returns the managed device already selected for reads, or empty when absent.
//
// Example: report the selected serial without querying the server.
func (r MCPNativeRead) Serial() string {
	if r.binding == nil {
		return ""
	}
	return r.binding.serial
}

// MCPNativeClear borrows only the fixed MCP clear stdio operation for an explicitly matched device.
// Different private field names prevent both value and pointer conversion between read and clear.
//
// Example: read registration cannot issue or exercise this independently admitted borrow.
type MCPNativeClear struct {
	clearBinding *nativeADBBinding
}

// Serial returns the managed device explicitly matched for clear, or empty when absent.
//
// Example: identify the device whose outcome the caller must report.
func (c MCPNativeClear) Serial() string {
	if c.clearBinding == nil {
		return ""
	}
	return c.clearBinding.serial
}

// dialNativeADB opens only a numeric loopback socket with no ambient selectors.
//
// Example: a selected IPv6 endpoint cannot fall back to IPv4.
func dialNativeADB(
	ctx context.Context,
	endpoint netip.AddrPort,
) (*net.TCPConn, error) {
	family := "tcp4"
	if endpoint.Addr().Is6() {
		family = "tcp6"
	}
	dialer := net.Dialer{Timeout: nativeADBHandshakeTimeout}
	conn, err := dialer.DialContext(ctx, family, endpoint.String())
	if err != nil {
		return nil, err
	}
	return conn.(*net.TCPConn), nil
}

// bindNativeADBAnchor ties the continuity socket to the device-list selection.
//
// Example: an incompatible server leaves the Binder selection intact but native requests fail closed.
func bindNativeADBAnchor(
	ctx context.Context,
	endpoint netip.AddrPort,
	device gadb.Device,
	anchor *net.TCPConn,
	openErr error,
) *nativeADBBinding {
	binding := &nativeADBBinding{endpoint: endpoint, serial: device.Serial()}
	if openErr != nil {
		binding.err = openErr
		return binding
	}
	id, err := strconv.ParseUint(device.DeviceInfo()["transport_id"], 10, 64)
	switch {
	case err != nil || id == 0:
		err = fmt.Errorf("selected device has no valid ADB transport ID")
	default:
		err = verifyNativeADBTransport(ctx, anchor, binding.serial, id)
	}
	if err != nil {
		binding.err = errors.Join(err, anchor.Close())
		return binding
	}
	binding.id = id
	binding.anchor.Store(anchor)
	return binding
}

// nativeADBAdmissionInterrupt owns cancellation notification for one pending handshake.
//
// Example: it wakes a blocked acknowledgement without touching the continuity socket or closing the exchange.
type nativeADBAdmissionInterrupt struct {
	conn   *net.TCPConn
	result chan error
}

// expire interrupts handshake I/O and records any deadline-setting error for its caller.
//
// Example: cancellation during transport selection wakes the pending admission.
func (i nativeADBAdmissionInterrupt) expire() {
	i.result <- i.conn.SetDeadline(time.Now())
}

// verifyNativeADBTransport selects the literal serial on conn and compares the returned transport ID.
//
// Example: an unplugged and reattached device with a new ID is not a valid substitute.
func verifyNativeADBTransport(
	ctx context.Context,
	conn *net.TCPConn,
	serial string,
	expectedID uint64,
) (_err error) {
	if serial == "" || len(serial) > 0xffff-len(nativeADBSelectPrefix) || strings.ContainsAny(serial, " \t\r\n\x00") {
		return fmt.Errorf("invalid literal ADB transport selector")
	}
	deadline := time.Now().Add(nativeADBHandshakeTimeout)
	if requestDeadline, ok := ctx.Deadline(); ok && requestDeadline.Before(deadline) {
		deadline = requestDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	interrupt := nativeADBAdmissionInterrupt{conn: conn, result: make(chan error, 1)}
	stop := context.AfterFunc(ctx, interrupt.expire)
	defer
	// Account for an admission cancellation without closing its caller-owned socket.
	//
	// Example: a deadline-setting failure is returned before the exchange can be passed on.
	func() {
		if !stop() {
			_err = errors.Join(_err, <-interrupt.result, ctx.Err())
		}
	}()

	request := nativeADBSelectPrefix + serial
	if _, err := fmt.Fprintf(conn, "%04x%s", len(request), request); err != nil {
		return fmt.Errorf("selecting bound ADB transport: %w", errors.Join(err, ctx.Err()))
	}
	var status [4]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		return fmt.Errorf("reading ADB transport admission: %w", errors.Join(err, ctx.Err()))
	}
	if string(status[:]) != "OKAY" {
		return fmt.Errorf("ADB transport admission refused or unsupported (status %q)", status)
	}
	var id [8]byte
	if _, err := io.ReadFull(conn, id[:]); err != nil {
		return fmt.Errorf("reading selected ADB transport ID: %w", errors.Join(err, ctx.Err()))
	}
	// ADB's local server writes its host-native TransportId directly to the socket.
	if selected := binary.NativeEndian.Uint64(id[:]); selected != expectedID {
		return fmt.Errorf("ADB transport changed for %q: selected %d, expected %d", serial, selected, expectedID)
	}
	return ctx.Err()
}
