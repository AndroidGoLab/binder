package camera

import (
	"context"
	"errors"
	"testing"
	"time"

	fwkDevice "github.com/AndroidGoLab/binder/android/frameworks/cameraservice/device"
	common "github.com/AndroidGoLab/binder/android/hardware/common"
	gfxCommon "github.com/AndroidGoLab/binder/android/hardware/graphics/common"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/gralloc"
	"github.com/AndroidGoLab/binder/igbp"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
	"golang.org/x/sys/unix"
)

// disconnectTestUser records disconnect attempts and can fail the first one.
//
// Example: verify that a device retains a failed disconnect for retry.
type disconnectTestUser struct {
	fwkDevice.ICameraDeviceUser
	calls int
	err   error
}

// Disconnect records the attempt and returns the configured failure once.
//
// Example: emulate a camera service rejecting its first disconnect.
func (u *disconnectTestUser) Disconnect(_ context.Context) error {
	u.calls++
	err := u.err
	u.err = nil
	return err
}

// TestDeviceCloseRetriesDisconnect checks failed and completed shutdown stages.
//
// Example: a caller retries Close after a transient disconnect failure.
func TestDeviceCloseRetriesDisconnect(t *testing.T) {
	t.Parallel()
	failure := errors.New("disconnect failed")
	user := &disconnectTestUser{err: failure}
	device := &Device{deviceUser: user}

	if err := device.Close(context.Background()); !errors.Is(err, failure) {
		t.Fatalf("first Close error = %v, want disconnect failure", err)
	}
	if err := device.Close(context.Background()); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	if err := device.Close(context.Background()); err != nil {
		t.Fatalf("completed Close: %v", err)
	}
	if user.calls != 2 {
		t.Fatalf("Disconnect calls = %d, want one failed and one successful attempt", user.calls)
	}
}

// closeTestConnection counts connection close attempts.
//
// Example: verify that a pending camera disconnect keeps its driver open.
type closeTestConnection struct {
	calls int
}

// Close records that connection cleanup was attempted.
//
// Example: observe the final session cleanup stage.
func (c *closeTestConnection) Close(_ context.Context) error {
	c.calls++
	return nil
}

// TestSessionRetainsConnectionUntilDeviceCloses checks staged retry ownership.
//
// Example: retry the session carried by a pending cleanup error.
func TestSessionRetainsConnectionUntilDeviceCloses(t *testing.T) {
	t.Parallel()
	failure := errors.New("disconnect failed")
	user := &disconnectTestUser{err: failure}
	conn := &closeTestConnection{}
	session := &Session{Device: &Device{deviceUser: user}, Connection: conn}

	err := session.Close(context.Background())
	var pending *PendingCleanupError
	if !errors.As(err, &pending) || !errors.Is(err, failure) || pending.Session != session {
		t.Fatalf("Close error = %v, want pending session and disconnect failure", err)
	}
	if conn.calls != 0 {
		t.Fatalf("connection closed while disconnect pending: %d calls", conn.calls)
	}
	if err := pending.Session.Close(context.Background()); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	if err := session.Close(context.Background()); err != nil {
		t.Fatalf("completed Close: %v", err)
	}
	if conn.calls != 1 || user.calls != 2 {
		t.Fatalf("disconnect calls = %d, connection closes = %d; want 2 and 1", user.calls, conn.calls)
	}
}

// registrationTestTransport records unregister attempts.
//
// Example: cancel the first producer release and retry later.
type registrationTestTransport struct {
	binder.Transport
	next       uintptr
	releases   []uintptr
	cancelOnce bool
}

// RegisterReceiver gives each registration its own cookie.
//
// Example: distinguish producer and callback cleanup.
func (t *registrationTestTransport) RegisterReceiver(_ context.Context, _ binder.TransactionReceiver) uintptr {
	t.next++
	return t.next
}

// UnregisterReceiver records the release and optionally cancels it.
//
// Example: verify callback release waits for producer release.
func (t *registrationTestTransport) UnregisterReceiver(_ context.Context, cookie uintptr) error {
	t.releases = append(t.releases, cookie)
	if t.cancelOnce {
		t.cancelOnce = false
		return context.Canceled
	}
	return nil
}

// TestDeviceCloseRetriesRegistrationBeforeCallback checks registration order.
//
// Example: retry canceled producer unregistration with a fresh context.
func TestDeviceCloseRetriesRegistrationBeforeCallback(t *testing.T) {
	t.Parallel()
	transport := &registrationTestTransport{cancelOnce: true}
	producer := binder.NewStubBinder(nil)
	callback := binder.NewStubBinder(nil)
	producer.RegisterWithTransport(context.Background(), transport)
	callback.RegisterWithTransport(context.Background(), transport)
	user := &disconnectTestUser{}
	device := &Device{deviceUser: user, producerBinder: producer, callbackBinder: callback}

	if err := device.Close(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("first Close error = %v, want cancellation", err)
	}
	if len(transport.releases) != 1 || transport.releases[0] != 1 {
		t.Fatalf("releases before retry = %v, want producer only", transport.releases)
	}
	if err := device.Close(context.Background()); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	if user.calls != 1 || len(transport.releases) != 3 ||
		transport.releases[1] != 1 || transport.releases[2] != 2 {
		t.Fatalf("disconnect calls = %d, releases = %v; want 1, [1 1 2]", user.calls, transport.releases)
	}
}

// requestTestBinder records capture request transactions.
//
// Example: verify a repeating capture is submitted only once.
type requestTestBinder struct {
	binder.IBinder
	calls int
}

// Transact returns a successful empty SubmitInfo response.
//
// Example: accept a repeating request without a camera service.
func (b *requestTestBinder) Transact(
	_ context.Context,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	b.calls++
	reply := parcel.New()
	reply.WriteInt32(0)
	reply.WriteInt32(0)
	return reply, nil
}

// requestTestUser supplies a recording binder to the camera device.
//
// Example: observe the actual request submission path.
type requestTestUser struct {
	fwkDevice.ICameraDeviceUser
	binder *requestTestBinder
}

// AsBinder returns the recording binder.
//
// Example: submit requests to a deterministic local endpoint.
func (u *requestTestUser) AsBinder() binder.IBinder {
	return u.binder
}

// TestCaptureSubmitsRepeatingRequestOnce checks repeated frame waits.
//
// Example: a canceled frame wait does not resubmit an active request.
func TestCaptureSubmitsRepeatingRequestOnce(t *testing.T) {
	t.Parallel()
	endpoint := &requestTestBinder{}
	device := &Device{
		configured: true,
		deviceUser: &requestTestUser{binder: endpoint},
		igbpStub:   igbp.NewProducerStub(1, 1, [4]*gralloc.Buffer{}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := range 2 {
		if _, err := device.nextFrame(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("frame wait %d: %v, want cancellation", i, err)
		}
	}
	if endpoint.calls != 1 {
		t.Fatalf("request submissions = %d, want 1", endpoint.calls)
	}
}

// TestDeviceCloseKeepsResourcesDuringDisconnectFailure checks real resources.
//
// Example: a failed remote shutdown leaves its mapped buffer and driver live.
func TestDeviceCloseKeepsResourcesDuringDisconnectFailure(t *testing.T) {
	// Keep this test serial so another test cannot reuse the closed fd
	// between Close and the F_GETFD assertion.
	fd, err := unix.MemfdCreate("camera-close", unix.MFD_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Ftruncate(fd, 4096); err != nil {
		if closeErr := unix.Close(fd); closeErr != nil {
			t.Errorf("close memfd: %v", closeErr)
		}
		t.Fatal(err)
	}
	buf := gralloc.NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fd)}})
	buf.Width, buf.Height, buf.Format = 16, 16, int32(gfxCommon.PixelFormatRgba8888)
	if err := buf.Mmap(); err != nil {
		if closeErr := buf.Close(); closeErr != nil {
			t.Errorf("close buffer: %v", closeErr)
		}
		t.Fatal(err)
	}
	transport := &registrationTestTransport{}
	producer := binder.NewStubBinder(nil)
	callback := binder.NewStubBinder(nil)
	producer.RegisterWithTransport(context.Background(), transport)
	callback.RegisterWithTransport(context.Background(), transport)
	failure := errors.New("disconnect failed")
	user := &disconnectTestUser{err: failure}
	device := &Device{deviceUser: user, producerBinder: producer, callbackBinder: callback}
	device.grallocBufs[0] = buf
	conn := &closeTestConnection{}
	session := &Session{Device: device, Connection: conn}
	t.Cleanup(
		// Retry cleanup if an earlier assertion stops the test.
		//
		// Example: release the mapped memfd after a failed assertion.
		func() {
			if err := session.Close(context.Background()); err != nil {
				t.Errorf("cleanup session: %v", err)
			}
		},
	)

	if err := session.Close(context.Background()); !errors.Is(err, failure) {
		t.Fatalf("first Close = %v, want disconnect failure", err)
	}
	if len(transport.releases) != 0 || conn.calls != 0 || buf.MappedData() == nil {
		t.Fatalf("pending shutdown released resources: registrations=%v connection=%d mapped=%t",
			transport.releases, conn.calls, buf.MappedData() != nil)
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil {
		t.Fatalf("buffer descriptor closed while disconnect pending: %v", err)
	}
	if err := session.Close(context.Background()); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	if len(transport.releases) != 2 || conn.calls != 1 || buf.MappedData() != nil {
		t.Fatalf("completed shutdown retained resources: registrations=%v connection=%d mapped=%t",
			transport.releases, conn.calls, buf.MappedData() != nil)
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		t.Fatalf("descriptor after cleanup: %v, want EBADF", err)
	}
}

// lookupFailureTransport fails the camera service lookup before registration.
//
// Example: model an unavailable service manager without a binder device.
type lookupFailureTransport struct {
	binder.VersionAwareTransport
	err    error
	closes int
}

// APILevel selects the legacy service manager lookup.
//
// Example: issue the fixed Android 10 lookup transaction.
func (*lookupFailureTransport) APILevel() int { return binder.APILevelAndroid10 }

// Transact returns the configured service lookup failure.
//
// Example: preserve the lookup error through camera.Connect.
func (t *lookupFailureTransport) Transact(
	_ context.Context,
	_ uint32,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	return nil, t.err
}

// Close records connection cleanup after a failed lookup.
//
// Example: confirm that the session closes the unused connection.
func (t *lookupFailureTransport) Close(context.Context) error {
	t.closes++
	return nil
}

// TestConnectServiceLookupFailureRetainsConnection tests initial acquisition.
//
// Example: a failed lookup leaves connection cleanup with the caller's session.
func TestConnectServiceLookupFailureRetainsConnection(t *testing.T) {
	t.Parallel()
	failure := errors.New("service lookup failed")
	transport := &lookupFailureTransport{err: failure}
	session := &Session{Connection: transport}
	device, err := Connect(context.Background(), servicemanager.New(transport), transport, "0")
	if device != nil || !errors.Is(err, failure) || transport.closes != 0 {
		t.Fatalf("Connect = (%v, %v), connection closes = %d", device, err, transport.closes)
	}
	if err := session.Close(context.Background()); err != nil {
		t.Fatalf("close session: %v", err)
	}
	if transport.closes != 1 {
		t.Fatalf("connection closes = %d, want 1", transport.closes)
	}
}

// zeroRegistrationTransport exposes a service but refuses callback registration.
//
// Example: verify Connect stops before calling the camera service.
type zeroRegistrationTransport struct {
	binder.VersionAwareTransport
	serviceCalls int
}

// APILevel selects the legacy service manager response format.
//
// Example: read a returned service handle without an AIDL status.
func (*zeroRegistrationTransport) APILevel() int { return binder.APILevelAndroid10 }

// ResolveCode supplies a transaction code for any generated proxy call.
//
// Example: observe an erroneous call made after failed registration.
func (*zeroRegistrationTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return 1, nil
}

// RegisterReceiver reports that registration did not succeed.
//
// Example: return the reserved zero cookie.
func (*zeroRegistrationTransport) RegisterReceiver(context.Context, binder.TransactionReceiver) uintptr {
	return 0
}

// Transact returns a service handle and rejects calls to that service.
//
// Example: detect an attempted ConnectDevice after registration failed.
func (t *zeroRegistrationTransport) Transact(
	_ context.Context,
	handle uint32,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	if handle != 0 {
		t.serviceCalls++
		return nil, errors.New("unexpected camera service call")
	}
	reply := parcel.New()
	reply.WriteStrongBinderLegacy(42)
	return reply, nil
}

// TestConnectRejectsZeroCallbackRegistration checks the first registration.
//
// Example: do not call ConnectDevice without a registered callback.
func TestConnectRejectsZeroCallbackRegistration(t *testing.T) {
	t.Parallel()
	transport := &zeroRegistrationTransport{}
	device, err := Connect(context.Background(), servicemanager.New(transport), transport, "0")
	if err == nil || device == nil {
		t.Fatalf("Connect = (%v, %v), want error and reachable cleanup owner", device, err)
	}
	if transport.serviceCalls != 0 {
		t.Fatalf("camera service called %d times after failed registration", transport.serviceCalls)
	}
	if err := device.Close(context.Background()); err != nil {
		t.Fatalf("close partial device: %v", err)
	}
}

// scriptedCameraAllocator returns owned buffers until its selected failure.
//
// Example: fail the second allocation after retaining the first buffer.
type scriptedCameraAllocator struct {
	buffers []*gralloc.Buffer
	failure error
	calls   int
}

// Allocate returns the next buffer or the configured allocation error.
//
// Example: exercise partial camera buffer acquisition.
func (a *scriptedCameraAllocator) Allocate(
	_ context.Context,
	_ int32,
	_ int32,
	_ Format,
	_ gfxCommon.BufferUsage,
) (*gralloc.Buffer, error) {
	i := a.calls
	a.calls++
	if i >= len(a.buffers) {
		return nil, a.failure
	}
	return a.buffers[i], nil
}

// configureTestUser fails configuration while allowing later disconnect.
//
// Example: stop setup at BeginConfigure after all buffers were acquired.
type configureTestUser struct {
	fwkDevice.ICameraDeviceUser
	failure     error
	disconnects int
	endpoint    *configureTestBinder
	endFailure  error
	endCalls    int
}

// BeginConfigure returns the configured service failure.
//
// Example: retain allocated buffers until the camera disconnects.
func (u *configureTestUser) BeginConfigure(context.Context) error { return u.failure }

// AsBinder returns the endpoint used by raw configuration transactions.
//
// Example: script metadata and CreateStream responses.
func (u *configureTestUser) AsBinder() binder.IBinder { return u.endpoint }

// EndConfigure records final configuration and returns its configured failure.
//
// Example: preserve a created stream when final configuration fails.
func (u *configureTestUser) EndConfigure(
	_ context.Context,
	_ fwkDevice.StreamConfigurationMode,
	_ fwkDevice.CameraMetadata,
	_ int64,
) error {
	u.endCalls++
	return u.endFailure
}

// Disconnect records successful remote shutdown.
//
// Example: allow session cleanup after a configuration failure.
func (u *configureTestUser) Disconnect(context.Context) error {
	u.disconnects++
	return nil
}

// cameraTestBuffer creates a mapped-capable owned memory file.
//
// Example: supply real cleanup resources to a scripted allocator.
func cameraTestBuffer(t *testing.T) *gralloc.Buffer {
	t.Helper()
	fd, err := unix.MemfdCreate("camera-allocation", unix.MFD_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Ftruncate(fd, 4096); err != nil {
		if closeErr := unix.Close(fd); closeErr != nil {
			t.Errorf("close memfd: %v", closeErr)
		}
		t.Fatal(err)
	}
	buf := gralloc.NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fd)}})
	buf.Width, buf.Height, buf.Format = 16, 16, int32(gfxCommon.PixelFormatRgba8888)
	t.Cleanup(
		// Release a buffer if an assertion stops its owning device early.
		//
		// Example: avoid leaking a memfd when configuration fails.
		func() {
			if err := buf.Close(); err != nil {
				t.Errorf("close test buffer: %v", err)
			}
		},
	)
	return buf
}

// TestConfigureStreamRetainsPartialAllocation checks failed acquisition.
//
// Example: close the first buffer after the second allocation fails.
func TestConfigureStreamRetainsPartialAllocation(t *testing.T) {
	t.Parallel()
	failure := errors.New("second allocation failed")
	buf := cameraTestBuffer(t)
	allocator := &scriptedCameraAllocator{buffers: []*gralloc.Buffer{buf}, failure: failure}
	user := &configureTestUser{}
	device := &Device{deviceUser: user, allocator: allocator}
	err := device.ConfigureStream(context.Background(), 16, 16, gfxCommon.PixelFormatRgba8888)
	if !errors.Is(err, failure) || allocator.calls != 2 || device.grallocBufs[0] != buf || buf.MappedData() == nil {
		t.Fatalf("configuration error = %v, allocations = %d, buffer retained = %t", err, allocator.calls, device.grallocBufs[0] == buf)
	}
	if err := device.Close(context.Background()); err != nil {
		t.Fatalf("close partial configuration: %v", err)
	}
	if user.disconnects != 1 || buf.MappedData() != nil {
		t.Fatalf("disconnects = %d, mapped = %t", user.disconnects, buf.MappedData() != nil)
	}
}

// TestConfigureStreamRetainsBuffersAfterServiceFailure checks configuration.
//
// Example: clean all four buffers after BeginConfigure fails.
func TestConfigureStreamRetainsBuffersAfterServiceFailure(t *testing.T) {
	t.Parallel()
	failure := errors.New("begin configure failed")
	buffers := []*gralloc.Buffer{cameraTestBuffer(t), cameraTestBuffer(t), cameraTestBuffer(t), cameraTestBuffer(t)}
	allocator := &scriptedCameraAllocator{buffers: buffers}
	user := &configureTestUser{failure: failure}
	device := &Device{deviceUser: user, allocator: allocator}
	if err := device.ConfigureStream(context.Background(), 16, 16, gfxCommon.PixelFormatRgba8888); !errors.Is(err, failure) {
		t.Fatalf("ConfigureStream = %v, want service failure", err)
	}
	for i, buf := range buffers {
		if device.grallocBufs[i] != buf || buf.MappedData() == nil {
			t.Fatalf("buffer %d was not retained and mapped", i)
		}
	}
	if err := device.Close(context.Background()); err != nil {
		t.Fatalf("close partial configuration: %v", err)
	}
	if user.disconnects != 1 {
		t.Fatalf("disconnects = %d, want 1", user.disconnects)
	}
	for i, buf := range buffers {
		if buf.MappedData() != nil {
			t.Fatalf("buffer %d remains mapped", i)
		}
	}
}

// configureTestBinder scripts the metadata and stream creation transactions.
//
// Example: fail CreateStream after a producer registration has been acquired.
type configureTestBinder struct {
	binder.IBinder
	streamFailure error
	streamCalls   int
}

// Transport reports that the scripted endpoint has no Binder namespace.
//
// Example: read unknown protocol capabilities before CreateStream.
func (*configureTestBinder) Transport() binder.VersionAwareTransport { return nil }

// Transact responds to camera configuration requests.
//
// Example: return preview metadata and a stream identifier.
func (b *configureTestBinder) Transact(
	_ context.Context,
	code binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	switch code {
	case fwkDevice.TransactionICameraDeviceUserCreateDefaultRequest:
		reply := parcel.New()
		reply.WriteInt32(0)
		reply.WriteInt32(1)
		header := parcel.WriteParcelableHeader(reply)
		reply.WriteByteArray([]byte{1})
		parcel.WriteParcelableFooter(reply, header)
		return reply, nil
	case fwkDevice.TransactionICameraDeviceUserCreateStream:
		b.streamCalls++
		if b.streamFailure != nil {
			return nil, b.streamFailure
		}
		reply := parcel.New()
		reply.WriteInt32(0)
		reply.WriteInt32(7)
		return reply, nil
	default:
		return nil, errors.New("unexpected camera transaction")
	}
}

// TestConfigureStreamRegistrationAndServiceFailures checks late setup failures.
//
// Example: retain buffers and release registrations after CreateStream fails.
func TestConfigureStreamRegistrationAndServiceFailures(t *testing.T) {
	t.Parallel()
	streamFailure := errors.New("create stream failed")
	endFailure := errors.New("end configure failed")
	cases := []struct {
		name             string
		zeroRegistration bool
		streamFailure    error
		endFailure       error
		wantStreamCalls  int
		wantEndCalls     int
		wantReleases     int
	}{
		{name: "producer registration", zeroRegistration: true},
		{name: "create stream", streamFailure: streamFailure, wantStreamCalls: 1, wantReleases: 1},
		{name: "end configure", endFailure: endFailure, wantStreamCalls: 1, wantEndCalls: 1, wantReleases: 1},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name,
			// Exercise one failure boundary with its own resources.
			//
			// Example: stop after producer registration failure.
			func(t *testing.T) {
				t.Parallel()
				buffers := []*gralloc.Buffer{cameraTestBuffer(t), cameraTestBuffer(t), cameraTestBuffer(t), cameraTestBuffer(t)}
				endpoint := &configureTestBinder{streamFailure: tc.streamFailure}
				user := &configureTestUser{endpoint: endpoint, endFailure: tc.endFailure}
				registered := &registrationTestTransport{}
				var transport binder.Transport = registered
				if tc.zeroRegistration {
					transport = &zeroRegistrationTransport{}
				}
				device := &Device{deviceUser: user, transport: transport, allocator: &scriptedCameraAllocator{buffers: buffers}}
				err := device.ConfigureStream(context.Background(), 16, 16, gfxCommon.PixelFormatRgba8888)
				if err == nil || (tc.streamFailure != nil && !errors.Is(err, tc.streamFailure)) ||
					(tc.endFailure != nil && !errors.Is(err, tc.endFailure)) {
					t.Fatalf("ConfigureStream = %v, want configured failure", err)
				}
				if endpoint.streamCalls != tc.wantStreamCalls || user.endCalls != tc.wantEndCalls {
					t.Fatalf("stream calls = %d, end calls = %d", endpoint.streamCalls, user.endCalls)
				}
				for i, buf := range buffers {
					if device.grallocBufs[i] != buf || buf.MappedData() == nil {
						t.Fatalf("buffer %d not retained after configuration failure", i)
					}
				}
				closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				if err := device.Close(closeCtx); err != nil {
					t.Fatalf("close failed configuration: %v", err)
				}
				if user.disconnects != 1 || len(registered.releases) != tc.wantReleases {
					t.Fatalf("disconnects = %d, producer releases = %v", user.disconnects, registered.releases)
				}
				for i, buf := range buffers {
					if buf.MappedData() != nil {
						t.Fatalf("buffer %d remains mapped", i)
					}
				}
			},
		)
	}
}

func (t *zeroRegistrationTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code}, nil
}
