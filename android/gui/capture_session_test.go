package gui

import (
	"context"
	"errors"
	"syscall"
	"testing"

	"github.com/AndroidGoLab/binder/android/hardware/common"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/gralloc"
	"github.com/AndroidGoLab/binder/igbp"
	"github.com/AndroidGoLab/binder/parcel"
)

func TestOpenCaptureRejectsInvalidDimensions(t *testing.T) {
	_, err := OpenCapture(context.Background(), CaptureOptions{SourceWidth: 1, SourceHeight: 1, Width: 0, Height: 1})
	if err == nil {
		t.Fatal("expected invalid dimensions to be rejected")
	}
}

func TestCaptureSessionCloseWaitsForBorrowedFrame(t *testing.T) {
	producer, err := igbp.NewFrameProducer(34, []*gralloc.Buffer{{Width: 1, Height: 1, Stride: 1, Format: 1}})
	if err != nil {
		t.Fatal(err)
	}
	req := parcel.New()
	req.WriteInterfaceToken(igbp.Descriptor)
	req.WriteUint32(1)
	req.WriteUint32(1)
	req.WriteInt32(1)
	req.WriteUint64(0)
	req.WriteBool(false)
	req.SetPosition(0)
	if _, err = producer.OnTransaction(context.Background(), igbp.DequeueBuffer, req); err != nil {
		t.Fatal(err)
	}
	req = parcel.New()
	req.WriteInterfaceToken(igbp.Descriptor)
	req.WriteInt32(0)
	req.WriteInt32(61)
	req.WriteInt32(0)
	req.WriteRawBytes(make([]byte, 61))
	req.SetPosition(0)
	if _, err = producer.OnTransaction(context.Background(), igbp.QueueBuffer, req); err != nil {
		t.Fatal(err)
	}
	s := &CaptureSession{producer: producer}
	frame, err := s.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Close(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("close with borrowed frame: %v", err)
	}
	if err := frame.Release(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(context.Background()); err == nil {
		t.Fatal("closed session accepted Next")
	}
}

type failingDisplayRemote struct {
	binder.IBinder
	destroyFails bool
}

func (r *failingDisplayRemote) Transact(_ context.Context, code binder.TransactionCode, _ binder.TransactionFlags, _ *parcel.Parcel) (*parcel.Parcel, error) {
	switch code {
	case 5:
		p := parcel.New()
		p.WriteStrongBinderLegacy(19)
		return p, nil
	case 8:
		return nil, errors.New("configure failed")
	case 6:
		if r.destroyFails {
			return nil, errors.New("destroy failed")
		}
		return parcel.New(), nil
	}
	return nil, errors.New("unexpected transaction")
}
func TestCaptureRetainsDisplayWhenDestroyFails(t *testing.T) {
	remote := &failingDisplayRemote{destroyFails: true}
	_, err := CreateVirtualDisplay(context.Background(), remote, nil, &virtualDisplayTransport{}, 29, binder.NewStubBinder(nil), 1, 1, 1, 1)
	var pending *VirtualDisplayCleanupError
	if !errors.As(err, &pending) {
		t.Fatalf("missing retryable display: %v", err)
	}
	s := &CaptureSession{display: pending.Display}
	remote.destroyFails = false
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureConfigureFailureWithSuccessfulDestroyNeedsNoRetry(t *testing.T) {
	remote := &failingDisplayRemote{}
	_, err := CreateVirtualDisplay(context.Background(), remote, nil, &virtualDisplayTransport{}, 29, binder.NewStubBinder(nil), 1, 1, 1, 1)
	var pending *VirtualDisplayCleanupError
	if err == nil || errors.As(err, &pending) {
		t.Fatalf("expected cleaned configure failure, got %v", err)
	}
}

type captureTestDriver struct {
	calls int
	err   error
}

func (d *captureTestDriver) Close(context.Context) error {
	d.calls++
	return d.err
}

type captureTestTransport struct {
	binder.Transport
	unregisters int
}

func (*captureTestTransport) RegisterReceiver(context.Context, binder.TransactionReceiver) uintptr {
	return 42
}

func (t *captureTestTransport) UnregisterReceiver(context.Context, uintptr) error {
	t.unregisters++
	return nil
}

func (*captureTestTransport) CanUnregisterReceiver() bool { return true }

func TestCaptureCloseRetainsResourcesWhileSerializationIsLeased(t *testing.T) {
	var fds [2]int
	if err := syscall.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[1])
	buffer := gralloc.NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fds[0])}})
	transport := &captureTestTransport{}
	stub := binder.NewStubBinder(nil)
	_, lease, err := binder.NewBinderSerializationContext(transport).AcquireLocalBinder(context.Background(), stub)
	if err != nil {
		t.Fatal(err)
	}
	driver := &captureTestDriver{}
	s := &CaptureSession{stub: stub, buffers: []*gralloc.Buffer{buffer}, driver: driver}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Close(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("close with serialization lease: %v", err)
	}
	var stat syscall.Stat_t
	if s.stub != stub || len(s.buffers) != 1 || s.driver != driver || driver.calls != 0 ||
		transport.unregisters != 0 || syscall.Fstat(fds[0], &stat) != nil {
		t.Fatal("close released resources while serialization was leased")
	}
	lease.Release()
	if err := s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.stub != nil || s.buffers != nil || s.driver != nil || driver.calls != 1 ||
		transport.unregisters != 1 || !errors.Is(syscall.Fstat(fds[0], &stat), syscall.EBADF) {
		t.Fatal("retry did not release each resource")
	}
}

func TestCaptureCloseContinuesAfterDriverError(t *testing.T) {
	driver := &captureTestDriver{err: errors.New("driver close failed")}
	s := &CaptureSession{driver: driver, stub: binder.NewStubBinder(nil)}
	if err := s.Close(context.Background()); !errors.Is(err, driver.err) {
		t.Fatalf("expected driver error, got %v", err)
	}
	if s.driver != nil || s.stub != nil {
		t.Fatal("terminal driver or stub was retained")
	}
	if err := s.Close(context.Background()); err != nil || driver.calls != 1 {
		t.Fatalf("terminal driver retried: calls=%d err=%v", driver.calls, err)
	}
}
