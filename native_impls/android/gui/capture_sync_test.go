package gui

import (
	"bytes"
	"context"
	"errors"
	"log"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/logger"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/facebookincubator/go-belt/tool/logger/implementation/stdlib"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// captureSyncTransport simulates asynchronous capture callbacks.
//
// Example: deliver a late response after a request is canceled.
type captureSyncTransport struct {
	binder.VersionAwareTransport
	receivers  chan binder.TransactionReceiver
	sent       chan struct{}
	released   chan struct{}
	submitErr  error
	releaseErr error
	inspect    func(binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel)
}

func (*captureSyncTransport) APILevel() int { return 34 }

// RegisterReceiver records a callback receiver.
//
// Example: deliver a response to the recorded receiver.
func (t *captureSyncTransport) RegisterReceiver(
	_ context.Context,
	r binder.TransactionReceiver,
) uintptr {
	t.receivers <- r
	return 1
}

// UnregisterReceiver records callback cleanup.
//
// Example: observe listener removal after cancellation.
func (t *captureSyncTransport) UnregisterReceiver(
	_ context.Context,
	_ uintptr,
) error {
	if t.releaseErr != nil {
		return t.releaseErr
	}
	t.released <- struct{}{}
	return nil
}

// CanUnregisterReceiver reports the test transport's cleanup capability.
//
// Example: permit a listener registration.
func (*captureSyncTransport) CanUnregisterReceiver() bool { return true }

func (*captureSyncTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{APILevel: 34, SurfaceComposerCapture: binder.SurfaceComposerCaptureAndroid14R35}
}

// ResolveCode supplies the test transaction code.
//
// Example: resolve the capture method.
func (*captureSyncTransport) ResolveCode(
	_ context.Context,
	_ string,
	_ string,
) (binder.TransactionCode, error) {
	return 26, nil
}

// ResolveMethodSignature uses the generated proxy's signature.
//
// Example: marshal CaptureArgs without signature adaptation.
func (*captureSyncTransport) ResolveMethodSignature(
	_ context.Context,
	_ string,
	_ string,
) []string {
	return nil
}

// Transact signals that the request was submitted.
//
// Example: wait until a callback can be delivered.
func (t *captureSyncTransport) Transact(
	_ context.Context,
	_ uint32,
	code binder.TransactionCode,
	flags binder.TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	if t.submitErr != nil {
		return nil, t.submitErr
	}
	if t.inspect != nil {
		t.inspect(code, flags, data)
	}
	t.sent <- struct{}{}
	return parcel.New(), nil
}

// TestCaptureDisplayByIdSyncCancelReleasesListener verifies cancellation cleanup.
//
// Example: a canceled request removes its callback.
func TestCaptureDisplayByIdSyncCancelReleasesListener(t *testing.T) {
	tr := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 1), sent: make(chan struct{}, 1), released: make(chan struct{}, 1)}
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	// Run capture concurrently so cancellation can interrupt its wait.
	// Example: a canceled request unregisters its listener.
	go func() { _, err := proxy.CaptureDisplayByIdSync(ctx, 1, CaptureArgs{}); done <- err }()
	<-tr.sent
	<-tr.receivers
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	select {
	case <-tr.released:
	default:
		require.FailNow(t, "listener not released")
	}
}

// TestCaptureDisplayByIdSyncLateResultDoesNotCompleteNextRequest verifies isolation.
//
// Example: a late callback cannot finish a later request.
func TestCaptureDisplayByIdSyncLateResultDoesNotCompleteNextRequest(t *testing.T) {
	tr := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 2), sent: make(chan struct{}, 2), released: make(chan struct{}, 2)}
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	// Submit the first request while the test controls its cancellation.
	// Example: cancel before a callback is delivered.
	go func() { _, err := proxy.CaptureDisplayByIdSync(ctx, 1, CaptureArgs{}); done <- err }()
	<-tr.sent
	first := <-tr.receivers
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	<-tr.released
	// Submit a second request before the first callback arrives.
	// Example: a late first callback must not complete this request.
	go func() {
		r, err := proxy.CaptureDisplayByIdSync(context.Background(), 1, CaptureArgs{})
		if r != nil {
			err = errors.Join(err, r.Close())
		}
		done <- err
	}()
	<-tr.sent
	second := <-tr.receivers
	// Construct a native callback with a chosen capture status.
	// Example: encode a failure for the abandoned request.
	reply := func(status int32) *parcel.Parcel {
		p := parcel.New()
		p.WriteInterfaceToken(DescriptorIScreenCaptureListener)
		p.WriteInt32(1)
		p.WriteBool(false)
		p.WriteBool(false)
		p.WriteInt32(status)
		p.WriteBool(false)
		p.WriteBool(false)
		p.WriteUint32(0)
		p.SetPosition(0)
		return p
	}
	_, err := first.OnTransaction(context.Background(), binder.FirstCallTransaction, reply(-1))
	require.NoError(t, err)
	select {
	case err := <-done:
		require.FailNowf(t, "late callback completed next capture", "%v", err)
	default:
	}
	_, err = second.OnTransaction(context.Background(), binder.FirstCallTransaction, reply(0))
	require.NoError(t, err)
	require.ErrorContains(t, <-done, "no buffer")
	<-tr.released
}

// unsupportedCaptureTransport simulates a resolvable code without a verified contract.
//
// Example: a caller supplied an override but the capture wire format is unknown.
type unsupportedCaptureTransport struct{ *captureSyncTransport }

func (*unsupportedCaptureTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{APILevel: 34}
}

func (*unsupportedCaptureTransport) CheckSurfaceComposerCapture() error {
	return errors.New("unrecognized test device")
}

// Transact records an unexpected request instead of waiting for a callback.
//
// Example: ensure an unsupported profile never reaches Binder IPC.
func (t *unsupportedCaptureTransport) Transact(
	_ context.Context,
	_ uint32,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	t.sent <- struct{}{}
	return nil, errors.New("unexpected transaction")
}

// TestCaptureDisplayByIdSyncRejectsUnverifiedContractBeforeIPC protects capture callers.
//
// Example: a manually resolved transaction code cannot bypass protocol checking.
func TestCaptureDisplayByIdSyncRejectsUnverifiedContractBeforeIPC(t *testing.T) {
	inner := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 1), sent: make(chan struct{}, 1), released: make(chan struct{}, 1)}
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(&unsupportedCaptureTransport{inner}, binder.CallerIdentity{}, 1))
	result, err := proxy.CaptureDisplayByIdSync(context.Background(), 1, CaptureArgs{})
	require.Nil(t, result)
	require.ErrorContains(t, err, "unrecognized test device")
	require.Empty(t, inner.receivers)
	require.Empty(t, inner.sent)
}

func TestCaptureOperationRetainsFrameAfterWaitCancellationAndReleaseFailure(t *testing.T) {
	ctx := context.Background()
	tr := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 1), sent: make(chan struct{}, 1), released: make(chan struct{}, 1)}
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	op, err := proxy.BeginCaptureDisplayByID(ctx, 1, CaptureArgs{})
	require.NoError(t, err)
	receiver := <-tr.receivers
	expired, cancel := context.WithCancel(ctx)
	cancel()
	frame, err := op.Wait(expired)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, frame)
	require.Empty(t, tr.released)
	require.NoError(t, sendCaptureFrame(ctx, receiver))
	assertDiscardedCaptureFrame(t, receiver)
	frame, err = op.Wait(ctx)
	require.NoError(t, err)
	require.NotNil(t, frame)
	fd := uintptr(frame.Buffer.Handle.Fds[0])

	tr.releaseErr = context.DeadlineExceeded
	require.ErrorIs(t, op.Close(expired), context.DeadlineExceeded)
	tr.releaseErr = nil
	require.NoError(t, op.Close(ctx))
	require.Len(t, tr.released, 1)
	assertDiscardedCaptureFrame(t, receiver)
	_, err = unix.FcntlInt(fd, unix.F_GETFD, 0)
	require.NoError(t, err)
	require.NoError(t, frame.Close())
	_, err = unix.FcntlInt(fd, unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}

func TestCaptureOperationSubmissionFailureReturnsRegisteredCloser(t *testing.T) {
	ctx := context.Background()
	submitErr := errors.New("delivery uncertain")
	tr := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 1), sent: make(chan struct{}, 1), released: make(chan struct{}, 1), submitErr: submitErr}
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	op, err := proxy.BeginCaptureDisplayByID(ctx, 1, CaptureArgs{})
	require.ErrorIs(t, err, submitErr)
	require.NotNil(t, op)
	require.NoError(t, sendCaptureFrame(ctx, <-tr.receivers))
	require.NoError(t, op.Close(ctx))
	require.Len(t, tr.released, 1)
	frame, err := op.Wait(ctx)
	require.Error(t, err)
	require.Nil(t, frame)
}

func sendCaptureFrame(ctx context.Context, receiver binder.TransactionReceiver) (resultErr error) {
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		return err
	}
	p := captureFrameParcel(int32(fds[0]))
	received := parcel.FromReceivedBytes(p.Data(), p.Objects())
	defer func() { resultErr = errors.Join(resultErr, received.Recycle(), p.Recycle(), unix.Close(fds[1])) }()
	_, err := receiver.OnTransaction(ctx, TransactionIScreenCaptureListenerOnScreenCaptureCompleted, received)
	return err
}

func assertDiscardedCaptureFrame(t *testing.T, receiver binder.TransactionReceiver) {
	t.Helper()
	var fds [2]int
	require.NoError(t, unix.Pipe(fds[:]))
	defer closeTestDescriptor(t, fds[1])
	p := captureFrameParcel(int32(fds[0]))
	received := parcel.FromReceivedBytes(p.Data(), p.Objects())
	defer func() {
		require.NoError(t, received.Recycle())
		require.NoError(t, p.Recycle())
	}()
	_, err := receiver.OnTransaction(context.Background(), TransactionIScreenCaptureListenerOnScreenCaptureCompleted, received)
	require.NoError(t, err)
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}

func captureFrameParcel(fd int32) *parcel.Parcel {
	p := parcel.New()
	p.WriteInterfaceToken(DescriptorIScreenCaptureListener)
	p.WriteInt32(1)
	p.WriteBool(true)
	writeGraphicBuffer(p, fd)
	p.WriteBool(false)
	p.WriteInt32(0)
	p.WriteBool(false)
	p.WriteBool(false)
	p.WriteUint32(42)
	p.SetPosition(0)
	return p
}

type captureRawServer struct {
	called bool
}

func (s *captureRawServer) OnScreenCaptureCompleted(_ context.Context, result ScreenCaptureResults) error {
	s.called = result.CapturedDataspace == 42 && result.Buffer != nil
	return result.Close()
}

func TestRawCaptureByIDRejectsUnknownProfileBeforeBinding(t *testing.T) {
	t.Parallel()
	tr := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 1), sent: make(chan struct{}, 1)}
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(&unsupportedCaptureTransport{tr}, binder.CallerIdentity{}, 1))
	listener := NewScreenCaptureListenerStub(new(captureRawServer))
	err := proxy.CaptureDisplayById(context.Background(), 1, CaptureArgs{}, listener)
	require.Error(t, err)
	require.Empty(t, tr.receivers)
	require.Empty(t, tr.sent)
}

func TestRawCaptureByIDPreservesFlatRequestAndCallback(t *testing.T) {
	t.Parallel()
	tr := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 1), sent: make(chan struct{}, 1)}
	tr.inspect = func(code binder.TransactionCode, flags binder.TransactionFlags, p *parcel.Parcel) {
		require.Equal(t, binder.SurfaceComposerCaptureAndroid14R35.CaptureDisplayByIDCode(), code)
		require.Equal(t, binder.FlagOneway|binder.FlagAcceptFDs, flags)
		p.SetPosition(0)
		token, err := p.ReadInterfaceToken()
		require.NoError(t, err)
		require.Equal(t, DescriptorISurfaceComposer, token)
		id, err := p.ReadInt64()
		require.NoError(t, err)
		require.Equal(t, int64(9), id)
		present, err := p.ReadInt32()
		require.NoError(t, err)
		require.Equal(t, int32(1), present)
		var args CaptureArgs
		require.NoError(t, args.UnmarshalParcel(p))
		require.Equal(t, float32(0.5), args.FrameScaleX)
	}
	ctx := context.Background()
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	server := new(captureRawServer)
	listener := NewScreenCaptureListenerStub(server)
	require.NoError(t, proxy.CaptureDisplayById(ctx, 9, CaptureArgs{FrameScaleX: 0.5}, listener))
	require.NoError(t, sendCaptureFrame(ctx, <-tr.receivers))
	require.True(t, server.called)
}

func (t *captureSyncTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}

func TestLateFailedCaptureReportsStatusWithoutReplacingFrame(t *testing.T) {
	var logs bytes.Buffer
	ctx := logger.CtxWithLogger(t.Context(), stdlib.New(log.New(&logs, "", 0), logger.LevelWarning))
	tr := &captureSyncTransport{receivers: make(chan binder.TransactionReceiver, 1), sent: make(chan struct{}, 1), released: make(chan struct{}, 1)}
	proxy := NewSurfaceComposerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	op, err := proxy.BeginCaptureDisplayByID(ctx, 1, CaptureArgs{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, op.Close(context.WithoutCancel(ctx))) })
	receiver := <-tr.receivers
	require.NoError(t, sendCaptureFrame(ctx, receiver))
	require.Empty(t, logs.String())

	p := parcel.New()
	defer func() { require.NoError(t, p.Recycle()) }()
	p.WriteInterfaceToken(DescriptorIScreenCaptureListener)
	p.WriteInt32(1)
	p.WriteBool(false)
	p.WriteBool(false)
	p.WriteInt32(-13)
	p.WriteBool(false)
	p.WriteBool(false)
	p.WriteUint32(0)
	p.SetPosition(0)
	reply, err := receiver.OnTransaction(ctx, TransactionIScreenCaptureListenerOnScreenCaptureCompleted, p)
	require.NoError(t, err)
	require.Nil(t, reply)
	require.Contains(t, logs.String(), "capture failed: status -13")
	frame, err := op.Wait(ctx)
	require.NoError(t, err)
	require.NotNil(t, frame)
	defer closeTestResult(t, frame)
	require.Equal(t, uint32(42), frame.CapturedDataspace)
}

type displayMethodDelegate struct{ binder.IBinder }

func (displayMethodDelegate) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	if err := ctx.Err(); err != nil {
		return binder.MethodMetadata{}, err
	}
	if descriptor != DescriptorISurfaceComposer || method != MethodISurfaceComposerGetPhysicalDisplayIds {
		return binder.MethodMetadata{}, binder.ErrUnknownMethod
	}
	return binder.MethodMetadata{Code: 99}, nil
}

func (d displayMethodDelegate) ResolveCode(ctx context.Context, descriptor, method string) (binder.TransactionCode, error) {
	metadata, err := d.ResolveMethod(ctx, binder.Descriptor(descriptor), binder.MethodName(method))
	return metadata.Code, err
}

func TestAndroid14DisplayCodeProjectsNativeMethodResolution(t *testing.T) {
	t.Parallel()
	adapter := android14DisplayBinder{IBinder: displayMethodDelegate{}}
	for method, want := range map[binder.MethodName]binder.TransactionCode{
		MethodISurfaceComposerGetDisplayState:       TransactionISurfaceComposerGetDisplayState,
		MethodISurfaceComposerGetPhysicalDisplayIds: 99,
	} {
		code, err := adapter.ResolveCode(t.Context(), DescriptorISurfaceComposer, string(method))
		require.NoError(t, err)
		metadata, err := adapter.ResolveMethod(t.Context(), DescriptorISurfaceComposer, method)
		require.NoError(t, err)
		require.Equal(t, want, metadata.Code)
		require.Equal(t, metadata.Code, code)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	code, err := adapter.ResolveCode(ctx, DescriptorISurfaceComposer, MethodISurfaceComposerGetDisplayState)
	require.ErrorIs(t, err, context.Canceled)
	metadata, err := adapter.ResolveMethod(ctx, DescriptorISurfaceComposer, MethodISurfaceComposerGetDisplayState)
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, metadata.Code)
	require.Equal(t, metadata.Code, code)
}
