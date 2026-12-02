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

// captureState tracks availability of the operation's single callback.
//
// Example: a canceled Wait leaves a pending operation unchanged.
type captureState uint8

const (
	// capturePending is waiting for the first callback or Close.
	//
	// Example: Wait blocks while the compositor renders.
	capturePending captureState = iota
	// captureReady has a callback result or error available for Wait.
	//
	// Example: a callback can arrive before Begin returns.
	captureReady
	// captureConsumed means that Wait transferred the only callback.
	//
	// Example: Close leaves the transferred result untouched.
	captureConsumed
	// captureClosed rejects callbacks and new waits.
	//
	// Example: a retry of Close can finish unregistering the listener.
	captureClosed
)

// CaptureOperation owns one registered by-ID capture until Close. It must not be copied.
//
// Example: retry Wait with another context without submitting another capture.
type CaptureOperation struct {
	mu      sync.Mutex
	state   captureState
	ready   chan struct{}
	reply   captureReply
	profile binder.SurfaceComposerCapture
	stub    *binder.StubBinder
}

// captureListener exposes the operation's callback without publishing its lifecycle methods.
//
// Example: register the listener with the endpoint's Binder transport.
type captureListener struct{ *CaptureOperation }

// CaptureCleanupError retains the operation when one-shot capture could not close it.
//
// Example: use errors.As to retry Operation.Close separately from a returned frame.
type CaptureCleanupError struct {
	Operation *CaptureOperation
	Err       error
}

// Error describes the failed cleanup.
//
// Example: log the failure without discarding the operation.
func (e *CaptureCleanupError) Error() string { return fmt.Sprintf("closing capture: %v", e.Err) }

// Unwrap exposes the cleanup cause.
//
// Example: match a context deadline with errors.Is.
func (e *CaptureCleanupError) Unwrap() error { return e.Err }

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
	if !c.deliver(captureReply{result: result, err: err}) {
		discardCaptureReply(ctx, captureReply{result: result, err: err})
	}
	return nil, nil
}

// deliver accepts the first callback and never replaces an accepted one.
//
// Example: a rejected callback leaves ownership with the callback receiver.
func (c *CaptureOperation) deliver(reply captureReply) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != capturePending {
		return false
	}
	c.reply = reply
	c.state = captureReady
	close(c.ready)
	return true
}

// discardCaptureReply closes a rejected result and reports decode or cleanup errors.
//
// Example: observe a late compositor failure without replacing the accepted frame.
func discardCaptureReply(
	ctx context.Context,
	reply captureReply,
) {
	err := reply.err
	if reply.result != nil {
		err = errors.Join(err, reply.result.Close())
	}
	if err != nil {
		logger.Warnf(ctx, "discarding late or duplicate capture callback: %v", err)
	}
}

// decodeCaptureReply validates and decodes a native capture callback.
//
// Example: reject a successful response that has no buffer.
func decodeCaptureReply(
	code binder.TransactionCode,
	p *parcel.Parcel,
	profile binder.SurfaceComposerCapture,
) (_ *ScreenCaptureResults, err error) {
	scope := p.BeginTypedFDDecode()
	defer scope.Finish(&err)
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
		return nil, fmt.Errorf("capture failed: status %d", result.FenceStatus)
	}
	if result.Buffer == nil {
		return nil, errors.New("capture returned no buffer")
	}
	scope.Commit()
	return result, nil
}

// Wait takes ownership of the callback result once. Context cancellation does
// not abandon the capture, so the caller may wait again with a fresh context.
//
// Example: wait within a UI deadline and still take the frame later.
func (c *CaptureOperation) Wait(ctx context.Context) (*ScreenCaptureResults, error) {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch c.state {
	case captureReady:
		reply := c.reply
		c.reply = captureReply{}
		c.state = captureConsumed
		return reply.result, reply.err
	case captureConsumed:
		return nil, errors.New("capture callback already consumed")
	default:
		return nil, errors.New("capture operation is closed")
	}
}

// Close abandons an unclaimed callback and unregisters the listener. It does
// not close a transferred frame. Retry if context interrupts unregistering.
//
// Example: close the operation even if submission reached Binder but returned an error.
func (c *CaptureOperation) Close(ctx context.Context) error {
	replyErr := c.closeUnclaimed()
	return errors.Join(replyErr, c.stub.Release(ctx))
}

// closeUnclaimed makes the operation terminal before cleaning up its retained reply.
//
// Example: release a result racing with Close without letting a waiter take it.
func (c *CaptureOperation) closeUnclaimed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == capturePending {
		close(c.ready)
	}
	c.state = captureClosed
	if c.reply.result != nil {
		if err := c.reply.result.Close(); err != nil {
			return err
		}
	}
	c.reply = captureReply{}
	return nil
}

// CaptureDisplayByIdSync submits, waits and closes a one-shot capture. Any
// returned result belongs to the caller, including when cleanup returns an
// error. Use BeginCaptureDisplayByID to control the wait and cleanup separately.
//
// Example: capture a physical display and defer the result's Close.
func (p *SurfaceComposerProxy) CaptureDisplayByIdSync(
	ctx context.Context,
	id int64,
	args CaptureArgs,
) (*ScreenCaptureResults, error) {
	op, err := p.BeginCaptureDisplayByID(ctx, id, args)
	if op == nil {
		return nil, err
	}
	var result *ScreenCaptureResults
	if err == nil {
		result, err = op.Wait(ctx)
	}
	if closeErr := op.Close(context.WithoutCancel(ctx)); closeErr != nil {
		err = errors.Join(err, &CaptureCleanupError{Operation: op, Err: closeErr})
	}
	return result, err
}

// BeginCaptureDisplayByID submits a capture with the endpoint's exact by-ID
// contract. A non-nil operation must be closed even if submission failed.
// Android 14 r35 honors pixel format, scale, dataspace, and seamless-transition
// hint in args; it ignores the other capture fields.
//
// Example: keep the operation available if a transaction fails after callback registration.
func (p *SurfaceComposerProxy) BeginCaptureDisplayByID(
	ctx context.Context,
	id int64,
	args CaptureArgs,
) (*CaptureOperation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p == nil || p.Remote == nil {
		return nil, errors.New("capture requires an endpoint")
	}
	t := p.Remote.Transport()
	if t == nil {
		return nil, errors.New("capture requires a transport")
	}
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
	op := &CaptureOperation{ready: make(chan struct{}), profile: caps.SurfaceComposerCapture}
	op.stub = binder.NewStubBinder(&captureListener{op})
	if op.stub.RegisterWithTransport(ctx, t) == 0 {
		return nil, errors.New("could not register capture listener")
	}
	return op, p.submitCaptureByID(ctx, code, id, args, op.stub, t, caps)
}

// validateRawCaptureByID requires the matching flat request and callback layouts.
//
// Example: reject a structured profile before a generated proxy binds its listener.
func validateRawCaptureByID(profile binder.SurfaceComposerCapture) error {
	if profile != binder.SurfaceComposerCaptureAndroid14R35 {
		return fmt.Errorf("SurfaceComposer capture profile %d requires the profile-aware by-ID operation", profile)
	}
	return nil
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
	transport binder.VersionAwareTransport,
	caps binder.ProtocolCapabilities,
) (resultErr error) {
	data := parcel.New()
	defer // Recycle the request and release its Binder serialization leases.
	//
	// Example: report a request cleanup failure even if submission reached the compositor.
	func() { resultErr = errors.Join(resultErr, data.Recycle()) }()
	data.SetTargetAPILevel(caps.APILevel)
	data.SetWireFeatures(caps.WireFeatures)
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
