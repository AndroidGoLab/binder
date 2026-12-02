//go:build android && (arm64 || (arm && cgo && binder_ahb_ndk))

package gralloc

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"github.com/AndroidGoLab/binder/android/hardware/common"
	gfx "github.com/AndroidGoLab/binder/android/hardware/graphics/common"
	"golang.org/x/sys/unix"
)

const (
	// nativeAHBAvailable identifies an Android target with a compiled native binding.
	//
	// Example: use the native allocator without falling back after a native error.
	nativeAHBAvailable = true
	// ahbDisplayUsage requests compositor-write and CPU-read access.
	//
	// Example: allocate a virtual display's CPU-readable output buffer.
	ahbDisplayUsage = uint64(gfx.BufferUsageCpuReadOften | gfx.BufferUsageGpuTexture | gfx.BufferUsageGpuRenderTarget | gfx.BufferUsageComposerOverlay)
	// ahbMaxBufferCount bounds an allocation batch.
	//
	// Example: reject a buffer count larger than a virtual display can use.
	ahbMaxBufferCount = 64
	// ahbMaxExportBytes bounds one native flattened buffer packet.
	//
	// Example: reject a truncated GraphicBuffer export rather than using partial metadata.
	ahbMaxExportBytes = 65536
	// scmMaxFD bounds the Linux SCM_RIGHTS descriptor array in one packet.
	//
	// Example: reserve enough control space for any native handle export.
	scmMaxFD = 253
)

// ahbOwner owns a native reference, transported descriptors and CPU lock state.
//
// Example: retain an allocation until every frame lease ends.
type ahbOwner struct {
	mu     sync.Mutex
	handle ahbHandle
	desc   ahbMetadata
	raw    []byte
	fds    []int32
	view   []int32
	locked bool
	closed bool
}

// importNativeGraphicBuffer acquires a native owner without changing the caller's state.
//
// Example: lazily import a structured capture to copy its pixels.
func importNativeGraphicBuffer(
	raw []byte,
	fds []int32,
	view []int32,
) (nativeBuffer, error) {
	if len(fds) == 0 {
		return nil, errors.New("AHardwareBuffer import has no owned descriptors")
	}
	d, err := decodeAHBMetadata(raw, len(fds))
	if err != nil {
		return nil, err
	}

	handle, err := importAHB(d, raw, fds)
	if err != nil {
		return nil, err
	}
	return &ahbOwner{handle: handle, desc: d, raw: raw, fds: fds, view: view}, nil
}

// flattened copies the original serialized GraphicBuffer metadata.
//
// Example: preserve the native identity during Binder transport.
func (o *ahbOwner) flattened() []byte { return append([]byte(nil), o.raw...) }

// unlock finishes CPU access while the owner mutex is held.
//
// Example: keep the allocation quarantined if unlocking fails.
func (o *ahbOwner) unlock() error {
	if err := o.handle.unlock(); err != nil {
		return err
	}
	o.locked = false
	return nil
}

// finish retries outstanding CPU unlock before buffer reuse.
//
// Example: refuse to release a frame when unlock still fails.
func (o *ahbOwner) finish() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.locked {
		return o.unlock()
	}
	return nil
}

// close releases native and descriptor resources once CPU access ends.
//
// Example: preserve a locked buffer and descriptors for a later cleanup attempt.
func (o *ahbOwner) close() (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return true, nil
	}
	if o.locked {
		if err := o.unlock(); err != nil {
			return false, err
		}
	}
	if err := o.handle.release(); err != nil {
		return false, err
	}

	o.closed = true
	var errs []error
	for _, fd := range o.fds {
		if err := unix.Close(int(fd)); err != nil {
			errs = append(errs, fmt.Errorf("close AHardwareBuffer descriptor: %w", err))
		}
	}
	for i := range o.view {
		o.view[i] = -1
	}
	o.fds, o.view = nil, nil
	return true, errors.Join(errs...)
}

// copyInto locks, copies packed RGBA rows and synchronously unlocks the allocation.
//
// Example: omit stride padding when extracting display pixels.
func (o *ahbOwner) copyInto(dst []byte) (result error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return errors.New("buffer closed")
	}
	if o.locked {
		return errors.New("buffer CPU access remains locked")
	}
	d := o.desc
	if err := validateRGBASize(d.width, d.height, dst); err != nil {
		return err
	}
	stridePixels := uint64(d.stride) * uint64(d.height)
	if stridePixels > uint64(math.MaxInt)/rgbaBytesPerPixel {
		return errors.New("invalid AHardwareBuffer readback size")
	}

	pixels, err := o.handle.lockRead(d.usage & uint64(gfx.BufferUsageCpuReadMask))
	if err != nil {
		return err
	}
	o.locked = true
	defer // Preserve the unlock error even if the native pixel address is invalid.
	//
	// Example: quarantine the allocation after a failed unlock.
	func() { result = errors.Join(result, o.unlock()) }()
	if pixels == nil {
		return errors.New("AHardwareBuffer_lock returned nil pixels")
	}

	src := unsafe.Slice((*byte)(pixels), int(stridePixels*rgbaBytesPerPixel))
	row := int(d.width) * rgbaBytesPerPixel
	stride := int(d.stride) * rgbaBytesPerPixel
	for y := range int(d.height) {
		copy(dst[y*row:(y+1)*row], src[y*stride:y*stride+row])
	}
	runtime.KeepAlive(o)
	return nil
}

// allocateNativeRGBA allocates CPU-readable display buffers through Android.
//
// Example: return a batch whose native handles survive Binder transport.
func allocateNativeRGBA(
	width int32,
	height int32,
	count int,
) (_ []*Buffer, result error) {
	if width <= 0 || height <= 0 || count < 1 || count > ahbMaxBufferCount {
		return nil, errors.New("invalid native buffer allocation dimensions or count")
	}

	want := ahbMetadata{width: uint32(width), height: uint32(height), layers: 1, format: uint32(gfx.PixelFormatRgba8888), usage: ahbDisplayUsage}
	buffers := make([]*Buffer, 0, count)
	defer // Release the partial batch on allocation failure.
	//
	// Example: close earlier buffers if a later allocation fails.
	func() {
		if result != nil {
			result = errors.Join(result, CloseBuffers(buffers))
		}
	}()

	data := make([]byte, ahbMaxExportBytes)
	control := make([]byte, unix.CmsgSpace(scmMaxFD*4))
	for range count {
		handle, err := allocateAHB(want)
		if err != nil {
			return nil, err
		}
		o := &ahbOwner{handle: handle}
		b := &Buffer{native: o, owner: &bufferOwner{}}
		buffers = append(buffers, b)

		d, err := o.handle.describe()
		if err != nil {
			return nil, err
		}
		if d.width != want.width || d.height != want.height {
			return nil, fmt.Errorf("unexpected AHardwareBuffer dimensions: %dx%d", d.width, d.height)
		}
		if err := d.validateRGBAReadback(); err != nil {
			return nil, err
		}
		o.desc = d

		raw, fds, err := receiveAHBExport(&o.handle, data, control)
		o.fds = fds // Own the received descriptors even if the message is rejected.
		if err != nil {
			return nil, err
		}
		ints, err := validateAHBMetadata(raw, d, len(fds))
		if err != nil {
			return nil, err
		}
		o.raw = append([]byte(nil), raw...)
		o.view = append([]int32(nil), fds...)
		b.Handle = common.NativeHandle{Fds: o.view, Ints: ints}
		b.owner.handleFDs = fds
		b.Width, b.Height, b.Stride, b.Format, b.Usage = d.width, d.height, int32(d.stride), int32(d.format), d.usage
	}
	return buffers, nil
}

// validateRGBAReadback checks the native geometry and usage with the capture readback rule.
//
// Example: reject GPU-only metadata before opening CPU access.
func (d ahbMetadata) validateRGBAReadback() error {
	b := Buffer{Width: d.width, Height: d.height, Stride: int32(d.stride), Format: int32(d.format), Usage: d.usage}
	return validateNativeRGBAReadback(&b, d.layers)
}

// receiveAHBExport reads one native export into caller-provided temporary storage.
// Received descriptors belong to the caller even on error.
//
// Example: close every delivered descriptor after a malformed export.
func receiveAHBExport(
	h *ahbHandle,
	data []byte,
	control []byte,
) (_ []byte, _ []int32, result error) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("create AHardwareBuffer export socket: %w", err)
	}
	defer // Include both socket close results after send and receive complete.
	//
	// Example: retain a successful receive's descriptors for cleanup if close fails.
	func() { result = errors.Join(result, closeAHBSockets(pair)) }()
	if err := h.sendHandle(pair[0]); err != nil {
		return nil, nil, err
	}

	n, on, flags, _, err := unix.Recvmsg(pair[1], data, control, unix.MSG_CMSG_CLOEXEC)
	if err != nil {
		return nil, nil, fmt.Errorf("receive AHardwareBuffer export: %w", err)
	}
	messages, parseErr := unix.ParseSocketControlMessage(control[:on])
	var errs []error
	if parseErr != nil {
		errs = append(errs, parseErr)
	}
	var fds []int32
	for _, message := range messages {
		rights, err := unix.ParseUnixRights(&message)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, fd := range rights {
			fds = append(fds, int32(fd))
		}
	}
	if flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
		errs = append(errs, errors.New("truncated AHardwareBuffer export"))
	}
	if len(errs) != 0 {
		return nil, fds, fmt.Errorf("validate AHardwareBuffer export: %w", errors.Join(errs...))
	}
	if len(fds) == 0 {
		return nil, nil, errors.New("AHardwareBuffer export contained no descriptors")
	}
	return data[:n], fds, nil
}

// closeAHBSockets closes both endpoints of a native handle transfer.
//
// Example: release a socket pair after a failed import.
func closeAHBSockets(pair [2]int) error {
	var errs []error
	for _, fd := range pair {
		if err := unix.Close(fd); err != nil {
			errs = append(errs, fmt.Errorf("close AHardwareBuffer socket: %w", err))
		}
	}
	return errors.Join(errs...)
}

// ahbCallError preserves both dispatch errors and native status codes.
//
// Example: distinguish an unavailable function from rejected allocation parameters.
func ahbCallError(
	op string,
	status int32,
	dispatchErr error,
) error {
	if dispatchErr != nil {
		return fmt.Errorf("%s: %w", op, dispatchErr)
	}
	if status != 0 {
		return fmt.Errorf("%s: status %d", op, status)
	}
	return nil
}
