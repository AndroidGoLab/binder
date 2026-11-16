package gralloc

import (
	"errors"
	"fmt"
	"sync"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	"golang.org/x/sys/unix"
)

// nativeBuffer owns an allocation and its CPU access state.
//
// Example: serialize a buffer without exposing native pointers.
type nativeBuffer interface {
	copyInto([]byte) error
	finish() error
	// close reports whether release is terminal independently of cleanup errors.
	//
	// Example: retain descriptors for retry when release has not occurred.
	close() (released bool, err error)
	flattened() []byte
}

// bufferOwner holds descriptor and mapping state shared by buffer copies.
//
// Example: a copied buffer releases its acquired descriptors only once.
type bufferOwner struct {
	mu        sync.Mutex
	mapping   bufferMapping
	handleFDs []int32
	fds       []int32
	closed    bool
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
	if b == nil || b.native == nil {
		return nil, false
	}
	return b.native.flattened(), true
}

// FinishCPUAccess completes any outstanding CPU access before buffer reuse.
//
// Example: keep a frame leased if a previous unlock still fails.
func (b *Buffer) FinishCPUAccess() error {
	if b == nil || b.native == nil {
		return nil
	}
	return b.native.finish()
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
	if b.native != nil {
		released, err := b.native.close()
		if !released {
			return err
		}
		o.closed = true
		b.Handle.Fds = nil
		return err
	}
	o.closed = true
	var errs []error
	for _, fd := range o.fds {
		if fd >= 0 {
			if err := unix.Close(int(fd)); err != nil {
				errs = append(errs, fmt.Errorf("close buffer descriptor: %w", err))
			}
		}
	}
	o.fds = nil
	b.Handle.Fds = nil
	return errors.Join(errs...)
}
