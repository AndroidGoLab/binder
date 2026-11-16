package gralloc

import (
	"errors"
	"fmt"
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

// Close releases the buffer after its producer and all leases have stopped.
// For native-owner-backed buffers, failure before release retains descriptors
// for retry; after release, owned descriptor slots are invalidated even when
// closing a descriptor fails. Such close errors must not be retried because
// the descriptor may be reused. Shared original slots reflect invalidation,
// but copied descriptor integers are borrowed and do not extend ownership.
// Close must not run concurrently with access to native handle entries.
//
// Example: release a capture allocation after the display is destroyed.
func (b *Buffer) Close() error {
	if b == nil {
		return nil
	}
	if b.native != nil {
		released, err := b.native.close()
		if released {
			// The native owner invalidates its authoritative descriptor slots.
			b.Handle.Fds = nil
		}
		return err
	}
	// TODO: Give non-native handles explicit shared ownership so shallow copies
	// cannot close a descriptor again after it has been reused.
	var errs []error
	for _, fd := range b.Handle.Fds {
		if fd >= 0 {
			if err := unix.Close(int(fd)); err != nil {
				errs = append(errs, fmt.Errorf("close buffer descriptor: %w", err))
			}
		}
	}
	b.Handle.Fds = nil
	return errors.Join(errs...)
}
