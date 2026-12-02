package gralloc

import (
	"encoding/binary"
	"errors"
	"fmt"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	"github.com/AndroidGoLab/binder/parcel"
	"golang.org/x/sys/unix"
)

// graphicBufferMagic identifies the flattened GraphicBuffer wire format.
//
// Example: reject a flattened buffer with a different magic value.
const graphicBufferMagic uint32 = 0x47423031

// ReadGraphicBuffer reads a flattened GraphicBuffer from a parcel.
// The wire format follows GraphicBuffer::unflatten():
//
//	int32(flattenedSize) + int32(fdCount) + raw[flattenedSize] + fd objects
//
// Received descriptors are transferred to the caller; descriptors in a
// borrowed parcel remain borrowed.
//
// Example: decode a GraphicBuffer while preserving its parcel's FD semantics.
func ReadGraphicBuffer(p *parcel.Parcel) (*Buffer, error) {
	return readEnrolledGraphicBuffer(p, graphicBufferPreserveOwnership)
}

// ReadOwnedGraphicBuffer returns a buffer whose descriptors the caller owns.
// Received descriptors transfer from the parcel; borrowed descriptors are
// duplicated with close-on-exec.
//
// Example: decode a capture result that can outlive its source parcel.
func ReadOwnedGraphicBuffer(p *parcel.Parcel) (*Buffer, error) {
	return readEnrolledGraphicBuffer(p, graphicBufferOwnDescriptors)
}

// ReadOwnedNativeGraphicBuffer owns a structured capture's transported descriptors.
// Android's mapper import is deferred until a consumer asks for CPU pixels.
//
// Example: retain a GPU-only frame without opening a native mapper.
func ReadOwnedNativeGraphicBuffer(p *parcel.Parcel) (*Buffer, error) {
	return readEnrolledGraphicBuffer(p, graphicBufferNativeReadback)
}

// TakeOwnedGraphicBuffer acquires a buffer for an enclosing semantic owner without enrolling it separately.
//
// Example: a capture result closes its buffer on partial decode or enclosing discard.
func TakeOwnedGraphicBuffer(p *parcel.Parcel) (*Buffer, error) {
	return readGraphicBuffer(p, graphicBufferOwnDescriptors)
}

// TakeOwnedNativeGraphicBuffer acquires a lazy native buffer for an enclosing semantic owner.
//
// Example: a structured capture adopts the buffer and enrolls the completed result.
func TakeOwnedNativeGraphicBuffer(p *parcel.Parcel) (*Buffer, error) {
	return readGraphicBuffer(p, graphicBufferNativeReadback)
}

// readEnrolledGraphicBuffer enrolls only the complete FD-owning buffer.
//
// Example: a failed enclosing frame releases the buffer once.
func readEnrolledGraphicBuffer(
	p *parcel.Parcel,
	mode graphicBufferMode,
) (*Buffer, error) {
	b, err := readGraphicBuffer(p, mode)
	if err == nil && len(b.owner.fds) != 0 {
		p.EnrollFDDecodeRelease(b)
	}
	return b, err
}

// ReleaseFDDecode releases a buffer discarded by its enclosing Parcel decode.
//
// Example: close the owned descriptors on aggregate rollback.
func (b *Buffer) ReleaseFDDecode() error { return b.Close() }

// graphicBufferMode specifies how to acquire and interpret received descriptors.
//
// Example: import a capture buffer instead of decoding its vendor-private layout.
type graphicBufferMode uint8

const (
	// graphicBufferPreserveOwnership leaves borrowed descriptors borrowed.
	//
	// Example: decode a parcel without duplicating a caller-owned descriptor.
	graphicBufferPreserveOwnership graphicBufferMode = iota
	// graphicBufferOwnDescriptors transfers received or duplicates borrowed descriptors.
	//
	// Example: retain a buffer after recycling its source parcel.
	graphicBufferOwnDescriptors
	// graphicBufferNativeReadback owns descriptors and defers the mapper import.
	//
	// Example: let Android's mapper interpret a captured handle.
	graphicBufferNativeReadback
)

// readGraphicBuffer decodes a native buffer with the requested FD ownership.
//
// Example: an owned decode duplicates borrowed FDs before returning.
func readGraphicBuffer(
	p *parcel.Parcel,
	mode graphicBufferMode,
) (*Buffer, error) {
	flattenedSize, err := p.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("reading flattenedSize: %w", err)
	}
	fdCount, err := p.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("reading fdCount: %w", err)
	}

	if flattenedSize < 13*4 {
		return nil, fmt.Errorf("flattened size %d too small (minimum 52)", flattenedSize)
	}

	raw, err := p.Read(int(flattenedSize))
	if err != nil {
		return nil, fmt.Errorf("reading flattened data: %w", err)
	}

	magic := binary.LittleEndian.Uint32(raw[0:4])
	if magic != graphicBufferMagic {
		return nil, fmt.Errorf("bad GraphicBuffer magic: 0x%08x (expected 0x%08x)", magic, graphicBufferMagic)
	}

	numFds := int32(binary.LittleEndian.Uint32(raw[40:44]))
	numInts := int32(binary.LittleEndian.Uint32(raw[44:48]))

	if numFds < 0 || numInts < 0 || numFds != fdCount {
		return nil, fmt.Errorf("fd count mismatch: header=%d, outer=%d", numFds, fdCount)
	}
	if int64(numInts)*4 != int64(len(raw)-52) {
		return nil, fmt.Errorf("native handle ints %d do not fit flattened size %d", numInts, len(raw))
	}

	// Read native_handle ints from the flattened data (after 13-word header).
	ints := make([]int32, numInts)
	for i := range ints {
		off := 52 + i*4
		ints[i] = int32(binary.LittleEndian.Uint32(raw[off : off+4]))
	}

	// Read FDs from parcel (as flat_binder_objects).
	fds := make([]int32, numFds)
	var acquired []int32
	for i := range fds {
		var fd int32
		var transferred bool
		if mode != graphicBufferPreserveOwnership {
			fd, err = p.TakeOwnedFileDescriptor()
			transferred = err == nil
		} else {
			fd, transferred, err = p.TakeFileDescriptorWithOwnership()
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("reading fd %d: %w", i, err), closeGraphicBufferFDs(acquired))
		}
		fds[i] = fd
		if transferred {
			acquired = append(acquired, fd)
		}
	}

	var b *Buffer
	handle := common.NativeHandle{Fds: fds, Ints: ints}
	if len(acquired) == len(fds) {
		b = NewOwnedBuffer(handle)
	} else {
		b = newBuffer(handle, acquired)
	}
	readGraphicBufferMetadata(b, raw)
	if mode == graphicBufferNativeReadback {
		b.owner.captureRaw = append([]byte(nil), raw...)
		b.owner.captureView = fds
	}
	return b, nil
}

// readGraphicBufferMetadata populates the public buffer description from a validated header.
//
// Example: rebuild the import description instead of using caller-mutable metadata.
func readGraphicBufferMetadata(b *Buffer, raw []byte) {
	b.Width = binary.LittleEndian.Uint32(raw[4:8])
	b.Height = binary.LittleEndian.Uint32(raw[8:12])
	b.Stride = int32(binary.LittleEndian.Uint32(raw[12:16]))
	b.Format = int32(binary.LittleEndian.Uint32(raw[16:20]))
	b.Usage = uint64(binary.LittleEndian.Uint32(raw[48:52]))<<32 | uint64(binary.LittleEndian.Uint32(raw[24:28]))
}

// closeGraphicBufferFDs releases descriptors acquired during a failed decode.
//
// Example: preserve every close error when a later descriptor is missing.
func closeGraphicBufferFDs(fds []int32) error {
	var errs []error
	for _, fd := range fds {
		if err := unix.Close(int(fd)); err != nil {
			errs = append(errs, fmt.Errorf("closing partially read fd: %w", err))
		}
	}
	return errors.Join(errs...)
}
