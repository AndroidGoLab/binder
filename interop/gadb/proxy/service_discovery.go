package proxy

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/AndroidGoLab/binder/servicemanager"
)

const (
	// serviceQueryMarker distinguishes target service discovery from raw transactions.
	//
	// Example: request the target's service list.
	serviceQueryMarker uint32 = 0xfffffffb

	// maxServiceNameBytes caps a serialized service name.
	//
	// Example: reject a response containing an oversized name.
	maxServiceNameBytes = 1024

	// maxServiceCount caps the number of names in one service query response.
	//
	// Example: validate a list count before allocation.
	maxServiceCount = 10000
)

// ListServices asks the daemon to enumerate services using the target kernel protocol.
//
// Example: enumerate Android 10 services without sending modern AIDL parcels.
func (rt *RemoteTransport) ListServices(ctx context.Context) ([]servicemanager.ServiceName, error) {
	return queryServices(ctx, rt, "", decodeServiceList)
}

// decodeServiceList parses the daemon's length-prefixed UTF-8 service names.
//
// Example: reject a name whose length exceeds the remaining frame.
func decodeServiceList(reply []byte) ([]servicemanager.ServiceName, error) {
	if len(reply) < 2 {
		return nil, fmt.Errorf("truncated service list")
	}
	count := int(binary.BigEndian.Uint16(reply))
	reply = reply[2:]
	if count > maxServiceCount || count > len(reply)/3 {
		return nil, fmt.Errorf("invalid service count: %d", count)
	}
	names := make([]servicemanager.ServiceName, count)
	for i := range names {
		if len(reply) < 2 {
			return nil, fmt.Errorf("missing service name at index %d", i)
		}
		n := int(binary.BigEndian.Uint16(reply))
		reply = reply[2:]
		if n == 0 || n > maxServiceNameBytes || n > len(reply) {
			return nil, fmt.Errorf("invalid service name length %d at index %d", n, i)
		}
		names[i] = servicemanager.ServiceName(reply[:n])
		reply = reply[n:]
	}
	if len(reply) != 0 {
		return nil, fmt.Errorf("unexpected trailing service list data")
	}
	return names, nil
}

// HasService checks presence on the target without exporting a Binder handle.
//
// Example: distinguish a missing service from a target-side discovery error.
func (rt *RemoteTransport) HasService(
	ctx context.Context,
	name servicemanager.ServiceName,
) (bool, error) {
	if len(name) == 0 || len(name) > maxServiceNameBytes {
		return false, fmt.Errorf("invalid service name length: %d", len(name))
	}
	return queryServices(ctx, rt, name, decodeServicePresence)
}

// decodeServicePresence parses the daemon's exact one-byte presence value.
//
// Example: zero means that the service was absent, not a discovery error.
func decodeServicePresence(reply []byte) (bool, error) {
	if len(reply) != 1 || reply[0] > 1 {
		return false, fmt.Errorf("invalid service presence reply")
	}
	return reply[0] == 1, nil
}

// queryServices exchanges one framed query; an empty name requests the list.
//
// Example: serialize name queries with feature and raw transaction requests.
func queryServices[T any](
	ctx context.Context,
	rt *RemoteTransport,
	name servicemanager.ServiceName,
	decode func([]byte) (T, error),
) (T, error) {
	var zero T
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err := rt.retired; err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	deadline := time.Now().Add(methodMetadataTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := rt.conn.SetDeadline(deadline); err != nil {
		return zero, rt.retireAndReturnError(fmt.Errorf("setting service discovery deadline: %w", err))
	}
	request := make([]byte, 6, 6+len(name))
	binary.BigEndian.PutUint32(request, serviceQueryMarker)
	binary.BigEndian.PutUint16(request[4:], uint16(len(name)))
	request = append(request, name...)
	if n, err := rt.conn.Write(request); err != nil || n != len(request) {
		if err == nil {
			err = io.ErrShortWrite
		}
		return zero, rt.retireAndReturnError(err)
	}
	status, body, err := ReadResponse(rt.conn)
	if err != nil {
		return zero, rt.retireAndReturnError(err)
	}
	if err := rt.conn.SetDeadline(time.Time{}); err != nil {
		return zero, rt.retireAndReturnError(err)
	}
	switch status {
	case 0:
		result, err := decode(body)
		if err != nil {
			return zero, rt.retireAndReturnError(err)
		}
		return result, ctx.Err()
	case 1:
		return zero, fmt.Errorf("target service discovery failed: %s", body)
	default:
		return zero, rt.retireAndReturnError(fmt.Errorf("unknown service discovery status %d", status))
	}
}

// answerServiceQuery delegates discovery to the daemon's ServiceManager.
//
// Example: lookup an Android 10 service without copying its native Binder reply.
func (d *Daemon) answerServiceQuery(
	ctx context.Context,
	conn net.Conn,
	negotiated bool,
) error {
	if !negotiated {
		return fmt.Errorf("service query before capability negotiation")
	}
	var nameLen uint16
	if err := binary.Read(conn, binary.BigEndian, &nameLen); err != nil {
		return err
	}
	if nameLen > maxServiceNameBytes {
		return fmt.Errorf("invalid service query length: %d", nameLen)
	}
	if nameLen != 0 {
		name := make([]byte, nameLen)
		if _, err := io.ReadFull(conn, name); err != nil {
			return err
		}
		svc, err := d.sm.CheckService(ctx, servicemanager.ServiceName(name))
		if err != nil {
			return WriteResponse(conn, 1, []byte(err.Error()))
		}
		body := [1]byte{}
		if svc != nil {
			body[0] = 1
		}
		return WriteResponse(conn, 0, body[:])
	}
	names, err := d.sm.ListServices(ctx)
	if err != nil {
		return WriteResponse(conn, 1, []byte(err.Error()))
	}
	if len(names) > maxServiceCount {
		return WriteResponse(conn, 1, []byte("too many services"))
	}
	body := binary.BigEndian.AppendUint16(nil, uint16(len(names)))
	for _, name := range names {
		if len(name) == 0 || len(name) > maxServiceNameBytes {
			return WriteResponse(conn, 1, []byte("invalid target service name length"))
		}
		body = binary.BigEndian.AppendUint16(body, uint16(len(name)))
		body = append(body, name...)
	}
	return WriteResponse(conn, 0, body)
}
