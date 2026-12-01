package gui

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/logger"
	"github.com/AndroidGoLab/binder/parcel"
)

// captureReply carries a decoded capture result or its error.
//
// Example: deliver one result to the waiting caller.
type captureReply struct {
	result *ScreenCaptureResults
	err    error
}

// captureListener coordinates callback delivery and abandonment.
//
// Example: a late callback closes its result after cancellation.
type captureListener struct {
	mu        sync.Mutex
	abandoned bool
	completed bool
	result    chan captureReply
	profile   binder.SurfaceComposerCapture
}

// captureContractDiagnostic explains why a transport has no verified capture profile.
//
// Example: report the unrecognized library build ID instead of only its API.
type captureContractDiagnostic interface {
	// CheckSurfaceComposerCapture returns a diagnostic for an unrecognized profile.
	//
	// Example: surface a loader or Build ID error before registering a listener.
	CheckSurfaceComposerCapture() error
}

// Descriptor identifies the callback interface.
//
// Example: validate the callback's Binder interface token.
func (*captureListener) Descriptor() string { return DescriptorIScreenCaptureListener }

// OnTransaction decodes and delivers one callback.
//
// Example: close a late result after the caller cancels.
func (c *captureListener) OnTransaction(
	ctx context.Context,
	code binder.TransactionCode,
	p *parcel.Parcel,
) (*parcel.Parcel, error) {
	result, err := decodeCaptureReply(code, p, c.profile)
	reply := captureReply{result: result, err: err}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.abandoned || c.completed {
		closeLateCapture(ctx, reply.result)
		return nil, nil
	}
	c.completed = true
	c.result <- reply
	return nil, nil
}

// closeLateCapture reports cleanup failures for an abandoned callback.
//
// Example: a canceled request releases a result that arrived too late.
func closeLateCapture(
	ctx context.Context,
	result *ScreenCaptureResults,
) {
	if result == nil {
		return
	}
	if err := result.Close(); err != nil {
		logger.Warnf(ctx, "closing late capture result: %v", err)
	}
}

// decodeCaptureReply validates and decodes a native capture callback.
//
// Example: reject a successful response that has no buffer.
func decodeCaptureReply(
	code binder.TransactionCode,
	p *parcel.Parcel,
	profile binder.SurfaceComposerCapture,
) (*ScreenCaptureResults, error) {
	if code != TransactionIScreenCaptureListenerOnScreenCaptureCompleted {
		return nil, fmt.Errorf("unexpected capture callback code %d", code)
	}
	token, err := p.ReadInterfaceToken()
	if err != nil {
		return nil, err
	}
	if token != DescriptorIScreenCaptureListener {
		return nil, fmt.Errorf("unexpected capture callback descriptor %q", token)
	}
	present, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if present != 1 {
		return nil, errors.New("capture result missing")
	}
	result := new(ScreenCaptureResults)
	if err := result.unmarshalCaptureByID(p, profile); err != nil {
		return nil, err
	}
	if result.FenceStatus != 0 {
		return nil, errors.Join(fmt.Errorf("capture failed: status %d", result.FenceStatus), result.Close())
	}
	if result.Buffer == nil {
		return nil, errors.Join(errors.New("capture returned no buffer"), result.Close())
	}
	return result, nil
}

// abandon rejects later callbacks and closes any queued result.
//
// Example: release a result racing with context cancellation.
func (c *captureListener) abandon() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.abandoned = true
	select {
	case reply := <-c.result:
		if reply.result != nil {
			return reply.result.Close()
		}
	default:
	}
	return nil
}

// CaptureDisplayByIdSync submits a capture and waits for its result. The caller
// owns the returned result and must close it; CopyRGBA waits for its fence.
// Android 14 r35 honors pixel format, scale, dataspace, and seamless-transition
// hint in args; its by-ID implementation ignores the other capture fields.
//
// Example: capture a physical display and defer the result's Close.
func (p *SurfaceComposerProxy) CaptureDisplayByIdSync(
	ctx context.Context,
	id int64,
	args CaptureArgs,
) (*ScreenCaptureResults, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.Remote == nil || p.Remote.Transport() == nil {
		return nil, errors.New("capture requires a transport")
	}
	t := p.Remote.Transport()
	caps := binder.ProtocolCapabilitiesFromBinder(p.Remote)
	code := caps.SurfaceComposerCapture.CaptureDisplayByIDCode()
	if code == 0 {
		if diagnostic, ok := t.(captureContractDiagnostic); ok {
			if err := diagnostic.CheckSurfaceComposerCapture(); err != nil {
				return nil, err
			}
		}
		return nil, errors.New("unsupported SurfaceComposer capture protocol")
	}
	unregister, ok := t.(binder.ReceiverUnregisterCapability)
	if !ok || !unregister.CanUnregisterReceiver() {
		return nil, errors.New("transport cannot unregister capture listener")
	}
	listener := &captureListener{result: make(chan captureReply, 1), profile: caps.SurfaceComposerCapture}
	stub := binder.NewStubBinder(listener)
	stub.RegisterWithTransport(context.Background(), t)
	if err := p.submitCaptureByID(ctx, code, id, args, stub, caps); err != nil {
		return nil, errors.Join(err, listener.abandon(), stub.Release(context.Background()))
	}
	select {
	case reply := <-listener.result:
		if err := stub.Release(context.Background()); err != nil {
			if reply.result != nil {
				err = errors.Join(err, reply.result.Close())
			}
			return nil, errors.Join(reply.err, err)
		}
		return reply.result, reply.err
	case <-ctx.Done():
		return nil, errors.Join(ctx.Err(), listener.abandon(), stub.Release(context.Background()))
	}
}

// submitCaptureByID sends the verified request independent of compiled layer
// capture bindings and of any other profile on the callback transport.
//
// Example: submit structured CaptureArgs and a local listener for Android 16.
func (p *SurfaceComposerProxy) submitCaptureByID(
	ctx context.Context,
	code binder.TransactionCode,
	id int64,
	args CaptureArgs,
	listener *binder.StubBinder,
	caps binder.ProtocolCapabilities,
) (resultErr error) {
	data := parcel.New()
	defer func() { resultErr = errors.Join(resultErr, data.Recycle()) }()
	data.SetTargetAPILevel(caps.APILevel)
	transport := p.Remote.Transport()
	data.SetBinderSerializationContext(binder.NewBinderSerializationContext(transport))
	data.WriteInterfaceToken(DescriptorISurfaceComposer)
	data.WriteInt64(id)
	data.WriteInt32(1)
	if err := args.marshalCaptureByID(ctx, data, caps.SurfaceComposerCapture); err != nil {
		return err
	}
	if err := binder.WriteBinderToParcel(ctx, data, listener, transport); err != nil {
		return err
	}
	reply, err := p.Remote.Transact(ctx, code, binder.FlagOneway, data)
	if reply != nil && reply != data {
		err = errors.Join(err, reply.Recycle())
	}
	return err
}
