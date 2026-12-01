package gralloc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	gfxCommon "github.com/AndroidGoLab/binder/android/hardware/graphics/common"
	"golang.org/x/sys/unix"
)

// nativeBuffer owns an allocation and its CPU access state.
//
// Example: serialize a buffer without exposing native pointers.
type nativeBuffer interface {
	// copyInto copies visible RGBA pixels into packed destination rows.
	//
	// Example: read a captured frame without copying stride padding.
	copyInto([]byte) error
	// finish waits for outstanding CPU access before reuse.
	//
	// Example: retry an unlock before returning a frame lease.
	finish() error
	// close reports whether release is terminal independently of cleanup errors.
	//
	// Example: retain descriptors for retry when release has not occurred.
	close() (released bool, err error)
	// flattened returns the serialized GraphicBuffer metadata.
	//
	// Example: preserve the original wire description when forwarding a frame.
	flattened() []byte
}

// bufferOwner holds descriptor and mapping state shared by buffer copies.
//
// Example: a copied buffer releases its acquired descriptors only once.
type bufferOwner struct {
	mu            sync.Mutex
	mapping       bufferMapping
	handleFDs     []int32
	fds           []int32
	closed        bool
	captureRaw    []byte
	captureView   []int32
	captureNative nativeBuffer
}

// NewOwnedBuffer transfers descriptor ownership to a shared buffer owner.
// The handle is borrowed metadata; callers must not close its descriptors.
//
// Example: wrap a newly acquired native handle before publishing the buffer.
func NewOwnedBuffer(handle common.NativeHandle) *Buffer {
	return ownBuffer(&Buffer{Handle: handle})
}

// newBuffer records only acquired descriptors while preserving handle metadata.
//
// Example: preserve borrowed parcel descriptors without closing them.
func newBuffer(handle common.NativeHandle, acquired []int32) *Buffer {
	return &Buffer{
		Handle: handle,
		owner:  &bufferOwner{fds: append([]int32(nil), acquired...), handleFDs: append([]int32(nil), handle.Fds...)},
	}
}

// ownBuffer transfers a constructed buffer's descriptors to its shared owner.
//
// Example: publish a buffer returned by an allocator.
func ownBuffer(b *Buffer) *Buffer {
	fds := append([]int32(nil), b.Handle.Fds...)
	b.owner = &bufferOwner{fds: fds, handleFDs: fds}
	return b
}

// FlattenedGraphicBuffer returns the original serialized metadata, when available.
// The buffer descriptors must remain open while the result is sent.
//
// Example: send the original metadata and its descriptors over Binder.
func (b *Buffer) FlattenedGraphicBuffer() ([]byte, bool) {
	if b == nil {
		return nil, false
	}
	if b.native != nil {
		return b.native.flattened(), true
	}
	if b.owner == nil {
		return nil, false
	}
	o := b.owner
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.captureRaw != nil {
		return append([]byte(nil), o.captureRaw...), true
	}
	if o.captureNative != nil {
		return o.captureNative.flattened(), true
	}
	return nil, false
}

// FinishCPUAccess completes any outstanding CPU access before buffer reuse.
//
// Example: keep a frame leased if a previous unlock still fails.
func (b *Buffer) FinishCPUAccess() error {
	if b == nil {
		return nil
	}
	if b.native != nil {
		return b.native.finish()
	}
	if b.owner == nil {
		return nil
	}
	o := b.owner
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.captureNative == nil {
		return nil
	}
	return o.captureNative.finish()
}

// nativeForRGBA imports a structured capture only when a consumer needs CPU access.
// The shared buffer owner retains descriptors independently of mapper support.
//
// Example: take and close a capture in a non-RGBA format without touching a mapper.
func (b *Buffer) nativeForRGBA() (nativeBuffer, error) {
	return b.captureNativeForRGBA(importNativeGraphicBuffer)
}

// captureNativeImporter acquires a native owner without changing caller-owned state.
// On success the returned owner takes responsibility for the supplied descriptor slots.
//
// Example: clone an Android capture while retaining the original frame on error.
type captureNativeImporter func(
	raw []byte,
	fds []int32,
	view []int32,
) (nativeBuffer, error)

// captureNativeForRGBA commits a native owner only after acquisition succeeds.
//
// Example: a failed import leaves the original capture available for Close or retry.
func (b *Buffer) captureNativeForRGBA(importCapture captureNativeImporter) (nativeBuffer, error) {
	if b == nil {
		return nil, nil
	}
	if b.native != nil {
		return b.native, nil
	}
	if b.owner == nil {
		return nil, nil
	}
	o := b.owner
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, errors.New("copy closed buffer")
	}
	if o.captureRaw == nil {
		return o.captureNative, nil
	}
	layers := binary.LittleEndian.Uint32(o.captureRaw[20:24])
	var view Buffer
	readGraphicBufferMetadata(&view, o.captureRaw)
	if err := validateNativeRGBAReadback(&view, layers); err != nil {
		return nil, err
	}
	native, err := importCapture(o.captureRaw, o.fds, o.captureView)
	if err != nil {
		return nil, fmt.Errorf("import capture for RGBA readback: %w", err)
	}
	o.captureNative = native
	o.fds = nil
	o.captureRaw = nil
	o.captureView = nil
	return o.captureNative, nil
}

// validateNativeRGBAReadback rejects layouts and usage that cannot be read as RGBA pixels.
//
// Example: a GPU-only capture is a valid owned buffer but cannot be copied to the CPU.
func validateNativeRGBAReadback(
	b *Buffer,
	layers uint32,
) error {
	usage := b.Usage & uint64(gfxCommon.BufferUsageCpuReadMask)
	if b.Width == 0 || b.Height == 0 || b.Stride < 0 || uint32(b.Stride) < b.Width ||
		layers != 1 || gfxCommon.PixelFormat(b.Format) != gfxCommon.PixelFormatRgba8888 ||
		(usage != uint64(gfxCommon.BufferUsageCpuReadRarely) && usage != uint64(gfxCommon.BufferUsageCpuReadOften)) {
		return fmt.Errorf("GraphicBuffer does not support RGBA readback: %dx%d stride=%d layers=%d format=%d usage=%#x",
			b.Width, b.Height, b.Stride, layers, b.Format, b.Usage)
	}
	return nil
}

// Close releases mapping and owned resources after producers and leases stop.
// Buffers created as literals borrow their descriptors. Constructed buffer
// copies share ownership; public handles and copied descriptor numbers are
// borrowed metadata and cannot extend the lifetime of the resources.
// Close must not run concurrently with use of a borrowed handle or mapping.
//
// Example: release a capture allocation after the display is destroyed.
func (b *Buffer) Close() error {
	if b == nil || b.owner == nil {
		return nil
	}
	o := b.owner
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		b.Handle.Fds = nil
		return nil
	}
	if err := b.munmapLocked(); err != nil {
		return err
	}
	native := b.native
	if native == nil {
		native = o.captureNative
	}
	if native != nil {
		released, err := native.close()
		if !released {
			return err
		}
		o.closed = true
		o.captureNative = nil
		b.Handle.Fds = nil
		return err
	}
	o.closed = true
	o.captureRaw = nil
	var errs []error
	for _, fd := range o.fds {
		if fd >= 0 {
			if err := unix.Close(int(fd)); err != nil {
				errs = append(errs, fmt.Errorf("close buffer descriptor: %w", err))
			}
		}
	}
	for i := range o.captureView {
		o.captureView[i] = -1
	}
	o.captureView = nil
	o.fds = nil
	b.Handle.Fds = nil
	return errors.Join(errs...)
}
