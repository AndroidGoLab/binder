package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/facebookincubator/go-belt/tool/logger"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// capabilityHandshakeTimeout bounds negotiation with an unresponsive daemon.
const capabilityHandshakeTimeout = 5 * time.Second

// methodMetadataTimeout bounds a metadata exchange if the caller has no earlier deadline.
//
// Example: release a stalled connection instead of blocking every subsequent tool.
const methodMetadataTimeout = 5 * time.Second

// RemoteTransport sends binder transactions over TCP to a device-side
// Daemon. It implements a Transact method compatible with generated
// proxy code.
type RemoteTransport struct {
	conn net.Conn
	// mu serializes all exchanges and guards the negotiated target metadata caches.
	mu             sync.Mutex
	featureAnswers map[string]wireFeatureState
	methodMetadata map[methodName]MethodMetadata
	capabilities   binder.ProtocolCapabilities
}

// NewRemoteTransport connects to the daemon at the given TCP address.
func NewRemoteTransport(
	addr string,
) (_ *RemoteTransport, _err error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connecting to daemon at %s: %w", addr, err)
	}

	if err := conn.SetDeadline(time.Now().Add(capabilityHandshakeTimeout)); err != nil {
		conn.Close()
		return nil, fmt.Errorf("setting capability deadline: %w", err)
	}
	if err := writeCapabilitiesRequest(conn); err != nil {
		conn.Close()
		return nil, fmt.Errorf("sending capability request: %w", err)
	}
	caps, err := readCapabilitiesResponse(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("negotiating capabilities: %w", err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, fmt.Errorf("clearing capability deadline: %w", err)
	}
	rt := &RemoteTransport{conn: conn, capabilities: caps, featureAnswers: make(map[string]wireFeatureState)}
	rt.capabilities.WireFeatures = remoteWireFeatures{transport: rt}
	return rt, nil
}

// Transact sends a binder transaction request to the remote daemon
// and returns the reply parcel.
func (rt *RemoteTransport) Transact(
	ctx context.Context,
	descriptor string,
	code uint32,
	flags uint32,
	data *parcel.Parcel,
) (_ *parcel.Parcel, _err error) {
	logger.Tracef(ctx, "RemoteTransport.Transact(%s, code=%d)", descriptor, code)
	defer func() { logger.Tracef(ctx, "/RemoteTransport.Transact: %v", _err) }()

	var rawData []byte
	if data != nil {
		rawData = data.Data()
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()

	if err := WriteRequest(rt.conn, descriptor, code, flags, rawData); err != nil {
		return nil, fmt.Errorf("sending request: %w", err)
	}

	statusCode, replyData, err := ReadResponse(rt.conn)
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	if statusCode != 0 {
		return nil, &TransactError{
			Descriptor: descriptor,
			Code:       binder.TransactionCode(code),
			StatusCode: statusCode,
		}
	}

	reply := parcel.FromBytes(replyData)
	reply.SetTargetAPILevel(rt.capabilities.APILevel)
	reply.SetDisplayInfoWireProfile(rt.capabilities.DisplayInfoWireProfile)
	reply.SetWireFeatures(rt.capabilities.WireFeatures)
	return reply, nil
}

// ResolveMethod asks the daemon for the target's code and optional signature.
// The returned signature is immutable for the life of this connection.
//
// Example: resolve IServiceManager.listServices without a host revision table.
func (rt *RemoteTransport) ResolveMethod(
	ctx context.Context,
	descriptor string,
	method string,
) (MethodMetadata, error) {
	name := methodName{Descriptor: descriptor, Method: method}
	if !name.valid() {
		return MethodMetadata{}, fmt.Errorf("invalid method query lengths: descriptor=%d method=%d", len(descriptor), len(method))
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return MethodMetadata{}, err
	}
	if metadata, ok := rt.methodMetadata[name]; ok {
		return metadata, nil
	}
	deadline := time.Now().Add(methodMetadataTimeout)
	if callerDeadline, ok := ctx.Deadline(); ok && callerDeadline.Before(deadline) {
		deadline = callerDeadline
	}
	if err := rt.conn.SetDeadline(deadline); err != nil {
		return MethodMetadata{}, fmt.Errorf("setting method lookup deadline: %w", err)
	}
	if err := writeMethodQuery(rt.conn, name); err != nil {
		return MethodMetadata{}, errors.Join(fmt.Errorf("sending method query: %w", err), rt.conn.Close())
	}
	answer, err := readMethodAnswer(rt.conn)
	if err != nil {
		return MethodMetadata{}, errors.Join(fmt.Errorf("reading method answer: %w", err), rt.conn.Close())
	}
	if err := rt.conn.SetDeadline(time.Time{}); err != nil {
		return MethodMetadata{}, errors.Join(fmt.Errorf("clearing method lookup deadline: %w", err), rt.conn.Close())
	}
	if err := ctx.Err(); err != nil {
		return MethodMetadata{}, err
	}
	if err := answer.err(name); err != nil {
		return MethodMetadata{}, err
	}
	if rt.methodMetadata == nil {
		rt.methodMetadata = make(map[methodName]MethodMetadata)
	}
	rt.methodMetadata[name] = answer.Metadata
	return answer.Metadata, nil
}

// ProtocolCapabilities returns the daemon's negotiated target snapshot.
//
// Example: choose a target-specific wire format on a non-Android host.
func (rt *RemoteTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return rt.capabilities
}

// Close closes the TCP connection to the daemon.
func (rt *RemoteTransport) Close() error {
	return rt.conn.Close()
}

// TransactError indicates that the daemon returned a non-zero status code.
type TransactError struct {
	Descriptor string
	Code       binder.TransactionCode
	StatusCode uint32
}

func (e *TransactError) Error() string {
	return fmt.Sprintf(
		"remote transact %s code=%d failed: daemon status %d",
		e.Descriptor, e.Code, e.StatusCode,
	)
}
