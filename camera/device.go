package camera

import (
	"context"
	"errors"
	"fmt"
	"io"

	gfxCommon "github.com/AndroidGoLab/binder/android/hardware/graphics/common"

	fwkDevice "github.com/AndroidGoLab/binder/android/frameworks/cameraservice/device"
	fwkService "github.com/AndroidGoLab/binder/android/frameworks/cameraservice/service"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/gralloc"
	"github.com/AndroidGoLab/binder/igbp"
	"github.com/AndroidGoLab/binder/logger"
	"github.com/AndroidGoLab/binder/servicemanager"
	"golang.org/x/sys/unix"
)

// bufferAllocator supplies buffers to a camera stream.
//
// Example: allocate every slot before configuring the camera service.
type bufferAllocator interface {
	// Allocate creates one owned camera buffer.
	//
	// Example: retain a returned buffer until stream shutdown.
	Allocate(context.Context, int32, int32, Format, gfxCommon.BufferUsage) (*gralloc.Buffer, error)
}

// serviceBufferAllocator obtains camera buffers through gralloc.
//
// Example: select the allocator available on the current device.
type serviceBufferAllocator struct {
	sm *servicemanager.ServiceManager
}

// Allocate creates one buffer using the service's allocator chain.
//
// Example: allocate a CPU-readable camera output buffer.
func (a serviceBufferAllocator) Allocate(
	ctx context.Context,
	width int32,
	height int32,
	format Format,
	usage gfxCommon.BufferUsage,
) (*gralloc.Buffer, error) {
	return gralloc.Allocate(ctx, a.sm, width, height, format, usage)
}

// Device represents a connected camera device with a configured capture
// stream. Use Connect to create, ConfigureStream to set up the stream,
// CaptureFrame to read frames, and Close to disconnect.
//
// Example: close the device before its borrowed transport.
type Device struct {
	sm        *servicemanager.ServiceManager
	transport binder.Transport
	allocator bufferAllocator

	deviceUser fwkDevice.ICameraDeviceUser
	callback   *deviceCallback
	cameraID   string
	callbackBinder *binder.StubBinder
	producerBinder *binder.StubBinder
	configureStarted bool
	configured bool
	repeating bool

	// Set after ConfigureStream.
	igbpStub    *igbp.ProducerStub
	grallocBufs [4]*gralloc.Buffer
	streamID    int32
	metadata    []byte
	width       int32
	height      int32
}

// Connect opens a camera device using a borrowed transport. On error, a
// nonnil device owns pending cleanup and must be closed before the transport.
//
// Example: retain the returned device even if connection fails.
func Connect(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
	transport binder.Transport,
	cameraID string,
) (_ *Device, _err error) {
	svc, err := sm.GetService(ctx, "android.frameworks.cameraservice.service.ICameraService/default")
	if err != nil {
		return nil, fmt.Errorf("getting camera service: %w", err)
	}

	proxy := fwkService.NewCameraServiceProxy(svc)
	cb := &deviceCallback{}
	stub := fwkDevice.NewCameraDeviceCallbackStub(cb)

	dev := &Device{
		sm: sm,
		transport: transport,
		callback: cb,
		cameraID: cameraID,
		callbackBinder: stub.AsBinder().(*binder.StubBinder),
	}
	if dev.callbackBinder.RegisterWithTransport(ctx, transport) == 0 {
		return dev, fmt.Errorf("register camera callback: transport returned zero cookie")
	}

	deviceUser, err := proxy.ConnectDevice(ctx, stub, cameraID)
	if err != nil {
		return dev, fmt.Errorf("ConnectDevice: %w", err)
	}
	dev.deviceUser = deviceUser
	return dev, nil
}

// ConfigureStream sets up a capture stream with the given dimensions and
// pixel format. It allocates gralloc buffers, creates an IGBP surface
// stub, and configures the camera for streaming.
//
// Example: configure a preview stream before capturing frames.
func (d *Device) ConfigureStream(
	ctx context.Context,
	width int32,
	height int32,
	format Format,
) error {
	if d.deviceUser == nil || d.configureStarted {
		return fmt.Errorf("camera is disconnected or stream configuration already started")
	}
	d.configureStarted = true
	d.width = width
	d.height = height

	allocator := d.allocator
	if allocator == nil {
		allocator = serviceBufferAllocator{sm: d.sm}
	}

	// Allocate gralloc buffers.
	for i := range d.grallocBufs {
		buf, err := allocator.Allocate(
			ctx,
			width,
			height,
			format,
			gfxCommon.BufferUsageCpuReadOften|gfxCommon.BufferUsageCpuWriteOften|gfxCommon.BufferUsageCameraOutput,
		)
		if err != nil {
			return fmt.Errorf("allocating gralloc buffer %d: %w", i, err)
		}
		d.grallocBufs[i] = buf
		logger.Debugf(ctx, "gralloc buffer %d: fds=%v ints=%v stride=%d", i, buf.Handle.Fds, buf.Handle.Ints, buf.Stride)
		if err := buf.Mmap(); err != nil {
			var goldfishErr *gralloc.GoldfishMappingError
			if !errors.As(err, &goldfishErr) || !errors.Is(err, unix.EPERM) {
				return fmt.Errorf("mmap gralloc buffer %d: %w", i, err)
			}
			// A claimed goldfish buffer can use ReadPixels' pread path.
			logger.Debugf(ctx, "mmap gralloc buffer %d: %v (using goldfish pread fallback)", i, err)
		}
	}

	// Begin configuration.
	if err := d.deviceUser.BeginConfigure(ctx); err != nil {
		return fmt.Errorf("BeginConfigure: %w", err)
	}

	// Get default request metadata.
	metadata, err := CreateDefaultRequest(ctx, d.deviceUser, fwkDevice.TemplateIdPREVIEW)
	if err != nil {
		return fmt.Errorf("CreateDefaultRequest: %w", err)
	}
	d.metadata = metadata

	// Create IGBP stub and stream.
	d.igbpStub = igbp.NewProducerStub(uint32(width), uint32(height), d.grallocBufs)
	igbpStubBinder := binder.NewStubBinder(d.igbpStub)
	d.producerBinder = igbpStubBinder
	if igbpStubBinder.RegisterWithTransport(ctx, d.transport) == 0 {
		return fmt.Errorf("register buffer producer: transport returned zero cookie")
	}

	streamID, err := CreateStreamWithSurface(ctx, d.deviceUser, d.transport, igbpStubBinder, width, height)
	if err != nil {
		return fmt.Errorf("CreateStream: %w", err)
	}
	d.streamID = streamID

	// End configuration.
	if err := d.deviceUser.EndConfigure(
		ctx,
		fwkDevice.StreamConfigurationModeNormalMode,
		fwkDevice.CameraMetadata{Metadata: []byte{}},
		0,
	); err != nil {
		return fmt.Errorf("EndConfigure: %w", err)
	}
	d.configured = true

	return nil
}

// CaptureFrame captures a frame and returns an owned pixel copy.
//
// Example: capture a frame after configuring the stream.
func (d *Device) CaptureFrame(ctx context.Context) ([]byte, error) {
	buf, err := d.nextFrame(ctx)
	if err != nil {
		return nil, err
	}
	return buf.ReadPixels(ctx)
}

// WriteFrame writes the mapped frame directly without an intermediate copy.
// The caller must exclude Close while the write is in progress.
//
// Example: write a captured YUV frame to a recording stream.
func (d *Device) WriteFrame(ctx context.Context, output io.Writer) error {
	buf, err := d.nextFrame(ctx)
	if err != nil {
		return err
	}
	data := buf.MappedData()
	if data == nil {
		return fmt.Errorf("frame buffer is not mapped")
	}
	n, err := output.Write(data)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

// nextFrame submits a request and returns the queued buffer.
//
// Example: obtain the next frame for copying or direct output.
func (d *Device) nextFrame(ctx context.Context) (*gralloc.Buffer, error) {
	if !d.configured {
		return nil, fmt.Errorf("stream not configured; call ConfigureStream first")
	}

	if !d.repeating {
		captureReq := fwkDevice.CaptureRequest{
			PhysicalCameraSettings: []fwkDevice.PhysicalCameraSettings{
				{
					Id: d.cameraID,
					Settings: fwkDevice.CaptureMetadataInfo{
						Tag: fwkDevice.CaptureMetadataInfoTagMetadata,
						Metadata: fwkDevice.CameraMetadata{Metadata: d.metadata},
					},
				},
			},
			StreamAndWindowIds: []fwkDevice.StreamAndWindowId{
				{StreamId: d.streamID, WindowId: 0},
			},
		}
		_, err := SubmitRequest(ctx, d.deviceUser, captureReq, true)
		if err == nil {
			d.repeating = true
		} else {
			// A one-shot request must be submitted for each frame.
			if _, err := SubmitRequest(ctx, d.deviceUser, captureReq, false); err != nil {
				return nil, fmt.Errorf("SubmitRequestList: %w", err)
			}
		}
	}

	// Wait for a frame to be queued.
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case slot := <-d.igbpStub.QueuedFrames():
		buf := d.igbpStub.SlotBuffer(slot)
		if buf == nil {
			return nil, fmt.Errorf("slot %d: buffer not assigned (dequeue may not have been called for this slot)", slot)
		}
		return buf, nil
	}
}

// Close releases camera resources in dependency order. A failed stage retains
// the remaining resources for retry; the borrowed transport must stay open.
//
// Example: retry Close with a fresh context after cancellation.
func (d *Device) Close(ctx context.Context) error {
	if d.deviceUser != nil {
		if err := d.deviceUser.Disconnect(ctx); err != nil {
			return fmt.Errorf("disconnect: %w", err)
		}
		d.deviceUser = nil
	}
	d.configured = false
	if d.producerBinder != nil {
		if err := d.producerBinder.Release(ctx); err != nil {
			return fmt.Errorf("release producer registration: %w", err)
		}
		d.producerBinder = nil
		d.igbpStub = nil
	}
	if d.callbackBinder != nil {
		if err := d.callbackBinder.Release(ctx); err != nil {
			return fmt.Errorf("release callback registration: %w", err)
		}
		d.callbackBinder = nil
	}
	for i, buf := range d.grallocBufs {
		if buf == nil {
			continue
		}
		if err := buf.Munmap(); err != nil {
			return fmt.Errorf("unmap buffer %d: %w", i, err)
		}
	}
	for i, buf := range d.grallocBufs {
		if buf == nil {
			continue
		}
		if err := buf.Close(); err != nil {
			return fmt.Errorf("close buffer %d: %w", i, err)
		}
		d.grallocBufs[i] = nil
	}
	return nil
}

// Connection is the independently owned transport lifetime used by a session.
//
// Example: a binder driver implements Connection.
type Connection interface {
	// Close releases the connection after the camera has shut down.
	//
	// Example: close a binder driver after disconnecting the camera.
	Close(context.Context) error
}

// DeviceCleanup shuts down a camera before its connection is closed.
//
// Example: a Device supplies this operation to its owning Session.
type DeviceCleanup interface {
	// Close releases camera resources in dependency order.
	//
	// Example: retry a canceled device shutdown.
	Close(context.Context) error
}

// Session owns camera cleanup and its connection in dependency order.
// Callers must not independently close the connection while the session lives.
//
// Example: create a session immediately after opening a binder driver.
type Session struct {
	Device DeviceCleanup
	Connection Connection
}

// PendingCleanupError retains a session whose camera cleanup needs another try.
//
// Example: use errors.As to retrieve Session and retry Close.
type PendingCleanupError struct {
	Session *Session
	Err error
}

// Error describes the failed cleanup operation.
//
// Example: report the pending cleanup to the caller.
func (e *PendingCleanupError) Error() string {
	return fmt.Sprintf("camera cleanup pending: %v", e.Err)
}

// Unwrap exposes the cause of pending cleanup.
//
// Example: check a canceled shutdown with errors.Is.
func (e *PendingCleanupError) Unwrap() error {
	return e.Err
}

// Close shuts down the device before consuming the connection.
//
// Example: retry a PendingCleanupError's session with a fresh context.
func (s *Session) Close(ctx context.Context) error {
	if s.Device != nil {
		if err := s.Device.Close(ctx); err != nil {
			return &PendingCleanupError{Session: s, Err: err}
		}
		s.Device = nil
	}
	if s.Connection != nil {
		conn := s.Connection
		s.Connection = nil
		return conn.Close(ctx)
	}
	return nil
}
