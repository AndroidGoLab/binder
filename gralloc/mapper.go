package gralloc

import "context"

// Mapper provides CPU access to gralloc buffers via the HIDL IMapper HAL.
//
// Example: fetch emulator output through the device's HIDL mapper.
type Mapper interface {
	// LockBuffer reads the buffer through the mapper.
	//
	// Example: fetch emulator GPU pixels into shared memory.
	LockBuffer(
		ctx context.Context,
		b *Buffer,
	) ([]byte, error)
}
