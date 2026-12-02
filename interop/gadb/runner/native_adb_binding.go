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

// NativeADBBinding borrows one server lifetime and the runner's selected transport.
//
// Example: a native request must match the transport from managed device selection, not rediscover it.
type NativeADBBinding struct {
	endpoint netip.AddrPort
	serial   string
	id       uint64
	anchor   *net.TCPConn
	err      error
}

// Serial returns the literal device already selected for the managed route.
//
// Example: clear admission can match its explicit serial to the managed binding.
func (b *NativeADBBinding) Serial() string { return b.serial }

// Close closes only the borrowed continuity socket, not the ADB server or its forwards.
//
// Example: session shutdown retires this native binding before deployment cleanup.
func (b *NativeADBBinding) Close() error {
	if b.anchor == nil {
		return nil
	}
	return b.anchor.Close()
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
) *NativeADBBinding {
	binding := &NativeADBBinding{endpoint: endpoint, serial: device.Serial()}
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
	binding.id, binding.anchor = id, anchor
	return binding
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
	cancelDeadline := make(chan error, 1)
	stop := context.AfterFunc(ctx,
		// Interrupt I/O on only the pending socket if admission is cancelled.
		//
		// Example: a blocked transport acknowledgement wakes on request cancellation.
		func() { cancelDeadline <- conn.SetDeadline(time.Now()) })
	defer
	// Account for an admission cancellation without closing its caller-owned socket.
	//
	// Example: a deadline-setting failure is returned before the exchange can be passed on.
	func() {
		if !stop() {
			_err = errors.Join(_err, <-cancelDeadline, ctx.Err())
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
