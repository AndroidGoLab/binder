package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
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
	conn    net.Conn
	retired error
	// mu serializes all exchanges and guards the negotiated target metadata caches.
	mu             sync.Mutex
	featureAnswers map[string]wireFeatureState
	methodMetadata map[methodName]binder.MethodMetadata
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

// Transact exchanges parcel bytes with the daemon. A request carrying transferable
// Binder objects or descriptors is rejected before I/O, and the connection remains
// usable. The daemon likewise refuses to publish a transfer-bearing reply as success.
//
// Example: after a refused descriptor-bearing request, send a byte-only request on the same connection.
func (rt *RemoteTransport) Transact(
	ctx context.Context,
	descriptor string,
	code uint32,
	flags uint32,
	data *parcel.Parcel,
) (_ *parcel.Parcel, _err error) {
	logger.Tracef(ctx, "RemoteTransport.Transact(%s, code=%d)", descriptor, code)
	defer
	// Trace the completed transaction and its final error.
	//
	// Example: correlate a remote failure with its request trace.
	func() { logger.Tracef(ctx, "/RemoteTransport.Transact: %v", _err) }()

	// Projection depends only on the caller's parcel and the immutable negotiated
	// API level. Reject oversized requests locally without waiting for the exchange.
	var first, second []byte
	if data != nil {
		if data.HasTransferMetadata() {
			return nil, fmt.Errorf("remote transaction cannot transfer Binder objects or file descriptors")
		}
		if rt.capabilities.APILevel == binder.APILevelAndroid10 {
			first, second = data.Android10RequestBytes()
		} else {
			first = data.Data()
		}
	}
	totalLen, err := requestBodyLength(descriptor, len(first)+len(second))
	if err != nil {
		return nil, err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err := rt.retired; err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := rt.conn.SetDeadline(deadline); err != nil {
			return nil, rt.retireAndReturnError(err)
		}
	}

	if err := writeRequest(rt.conn, descriptor, code, flags, totalLen, first, second); err != nil {
		return nil, rt.retireAndReturnError(fmt.Errorf("sending request: %w", err))
	}

	statusCode, replyData, err := ReadResponse(rt.conn)
	if err != nil {
		return nil, rt.retireAndReturnError(fmt.Errorf("reading response: %w", err))
	}

	if _, ok := ctx.Deadline(); ok {
		if err := rt.conn.SetDeadline(time.Time{}); err != nil {
			return nil, rt.retireAndReturnError(err)
		}
	}
	if statusCode != 0 && (statusCode != statusTransactFailed || len(replyData) != 0) {
		return nil, rt.retireAndReturnError(fmt.Errorf("invalid raw transaction status %d with %d data bytes", statusCode, len(replyData)))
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
// The caller may retain or modify the returned signature.
//
// Example: resolve IServiceManager.listServices without a host revision table.
func (rt *RemoteTransport) ResolveMethod(
	ctx context.Context,
	descriptor binder.Descriptor,
	method binder.MethodName,
) (binder.MethodMetadata, error) {
	name := methodName{Descriptor: descriptor, Method: method}
	if !name.valid() {
		return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("invalid method query lengths: descriptor=%d method=%d", len(descriptor), len(method))}
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if err := rt.retired; err != nil {
		return binder.MethodMetadata{}, err
	}
	if err := ctx.Err(); err != nil {
		return binder.MethodMetadata{}, err
	}
	if metadata, ok := rt.methodMetadata[name]; ok {
		metadata.Signature = slices.Clone(metadata.Signature)
		return metadata, nil
	}
	deadline := time.Now().Add(methodMetadataTimeout)
	if callerDeadline, ok := ctx.Deadline(); ok && callerDeadline.Before(deadline) {
		deadline = callerDeadline
	}
	if err := rt.conn.SetDeadline(deadline); err != nil {
		return binder.MethodMetadata{}, rt.retireAndReturnError(fmt.Errorf("setting method lookup deadline: %w", err))
	}
	if err := writeMethodQuery(rt.conn, name); err != nil {
		return binder.MethodMetadata{}, rt.retireAndReturnError(fmt.Errorf("sending method query: %w", err))
	}
	answer, err := readMethodAnswer(rt.conn)
	if err != nil {
		return binder.MethodMetadata{}, rt.retireAndReturnError(fmt.Errorf("reading method answer: %w", err))
	}
	if err := rt.conn.SetDeadline(time.Time{}); err != nil {
		return binder.MethodMetadata{}, rt.retireAndReturnError(fmt.Errorf("clearing method lookup deadline: %w", err))
	}
	if err := ctx.Err(); err != nil {
		return binder.MethodMetadata{}, err
	}
	if err := answer.err(name); err != nil {
		return binder.MethodMetadata{}, err
	}
	if rt.methodMetadata == nil {
		rt.methodMetadata = make(map[methodName]binder.MethodMetadata)
	}
	rt.methodMetadata[name] = answer.Metadata
	answer.Metadata.Signature = slices.Clone(answer.Metadata.Signature)
	return answer.Metadata, nil
}

// retireAndReturnError retires the stream and returns its stored failure; caller holds mu.
//
// Example: stop further stream I/O after a short frame write; local validation still runs.
func (rt *RemoteTransport) retireAndReturnError(cause error) error {
	rt.retireStream(cause)
	return rt.retired
}

// retireStream closes the stream and retains both errors; caller holds mu.
//
// Example: record failed feature I/O for the next operation that returns an error.
func (rt *RemoteTransport) retireStream(cause error) {
	rt.retired = errors.Join(cause, rt.conn.Close())
}

// ProtocolCapabilities returns the daemon's negotiated target snapshot.
//
// Example: choose a target-specific wire format on a non-Android host.
func (rt *RemoteTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return rt.capabilities
}

// Close closes the TCP connection to the daemon.
//
// Example: detach from a borrowed daemon without stopping it.
func (rt *RemoteTransport) Close() error {
	err := rt.conn.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// TransactError indicates that the daemon returned a non-zero status code.
//
// Example: distinguish a target transaction refusal from transport I/O failure.
type TransactError struct {
	Descriptor string
	Code       binder.TransactionCode
	StatusCode uint32
}

// Error describes the rejected transaction and its daemon status.
//
// Example: report the target descriptor and transaction code to the caller.
func (e *TransactError) Error() string {
	return fmt.Sprintf(
		"remote transact %s code=%d failed: daemon status %d",
		e.Descriptor, e.Code, e.StatusCode,
	)
}
