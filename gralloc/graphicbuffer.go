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

// ReadGraphicBufferChild decodes an owned GraphicBuffer and installs it through the active owner's typed field selector.
// The native flag selects mapper-backed handling for structured capture.
//
// Example: decode and adopt the gain map of a capture using the portable layout.
func ReadGraphicBufferChild[Field ~uint8](
	reader parcel.SemanticFDReader,
	field Field,
	native bool,
) error {
	mode := graphicBufferOwnDescriptors
	if native {
		mode = graphicBufferNativeReadback
	}
	child, err := reader.DecodeChild(&graphicBufferDecode{mode: mode})
	if err != nil {
		return err
	}
	return parcel.AdoptFDChild[Field, GraphicBufferChild](child, field)
}

// graphicBufferDecode owns the result and its acquisition mode during decode.
//
// Example: each nested capture field gets an independent pending owner.
type graphicBufferDecode struct {
	buffer *Buffer
	mode   graphicBufferMode
}

// GraphicBufferChild is a completed buffer view for installation by the active aggregate owner.
//
// Example: a capture installer places the buffer in its gain map field.
type GraphicBufferChild struct {
	buffer *Buffer
}

// Buffer views the completed child for installation by its active aggregate owner.
//
// Example: place the buffer in the capture field that will release it after adoption.
func (c GraphicBufferChild) Buffer() *Buffer { return c.buffer }

// FDChildView projects the completed buffer without exposing its pending decoder.
//
// Example: pass a completed frame to the active capture's installer.
func (d *graphicBufferDecode) FDChildView() GraphicBufferChild {
	return GraphicBufferChild{buffer: d.buffer}
}

// DecodeFDs builds one GraphicBuffer using the invocation-bound descriptor reader.
//
// Example: decode a buffer without giving its inner FDs a second owner.
func (d *graphicBufferDecode) DecodeFDs(
	p *parcel.Parcel,
	reader parcel.SemanticFDReader,
) error {
	var err error
	d.buffer, err = readGraphicBuffer(p, reader, d.mode)
	return err
}

// ReleaseFDDecode closes the GraphicBuffer if its enclosing decode aborts.
//
// Example: release a valid buffer rejected by a later aggregate field.
func (d *graphicBufferDecode) ReleaseFDDecode() error { return d.buffer.Close() }

// readEnrolledGraphicBuffer constructs and hands off a single completed owner.
//
// Example: a failed enclosing frame releases the buffer once.
func readEnrolledGraphicBuffer(
	p *parcel.Parcel,
	mode graphicBufferMode,
) (*Buffer, error) {
	d := &graphicBufferDecode{mode: mode}
	if err := p.DecodeFDSemanticOwner(d); err != nil {
		return nil, err
	}
	return d.buffer, nil
}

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
	reader parcel.SemanticFDReader,
	mode graphicBufferMode,
) (_ *Buffer, resultErr error) {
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
	complete := false
	defer // Release the partial descriptor set unless its buffer was constructed.
	//
	// Example: unwind even if the buffer construction panics.
	func() {
		if !complete {
			resultErr = errors.Join(resultErr, closeGraphicBufferFDs(acquired))
		}
	}()
	for i := range fds {
		var fd int32
		var transferred bool
		if mode != graphicBufferPreserveOwnership {
			fd, err = reader.TakeOwnedFileDescriptor()
			transferred = err == nil
		} else {
			fd, transferred, err = reader.TakeFileDescriptorWithOwnership()
		}
		if err != nil {
			return nil, fmt.Errorf("reading fd %d: %w", i, err)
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
	complete = true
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
