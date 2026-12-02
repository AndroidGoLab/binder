package gralloc

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/android/hardware/common"
	"github.com/AndroidGoLab/binder/android/hardware/graphics/allocator"
	gfx "github.com/AndroidGoLab/binder/android/hardware/graphics/common"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
	"golang.org/x/sys/unix"
)

const (
	// pixelDescriptorBytes is the Android 14 gchips gralloc4 descriptor size.
	//
	// Example: its final byte contains the empty descriptor name.
	pixelDescriptorBytes = 37
	// pixelDescriptorVersion identifies the gchips gralloc4 wire ABI.
	//
	// Example: the first descriptor word contains version 40.
	pixelDescriptorVersion = 40
	// pixelRGBAUsage requests CPU reads and GPU/compositor output.
	//
	// Example: a virtual display renders into a CPU-readable RGBA buffer.
	pixelRGBAUsage = uint64(gfx.BufferUsageCpuReadOften | gfx.BufferUsageGpuTexture | gfx.BufferUsageGpuRenderTarget | gfx.BufferUsageComposerOverlay)
)

// pixelDescriptor serializes the Android 14 gchips allocator descriptor.
//
// Example: encode a 360 by 800 RGBA8888 frame request.
func pixelDescriptor(width, height int32) ([]byte, error) {
	if width <= 0 || height <= 0 {
		return nil, errors.New("buffer dimensions must be positive")
	}
	desc := make([]byte, pixelDescriptorBytes)
	binary.LittleEndian.PutUint32(desc, pixelDescriptorVersion)
	binary.LittleEndian.PutUint32(desc[4:], uint32(width))
	binary.LittleEndian.PutUint32(desc[8:], uint32(height))
	binary.LittleEndian.PutUint32(desc[12:], 1)
	binary.LittleEndian.PutUint32(desc[16:], uint32(gfx.PixelFormatRgba8888))
	binary.LittleEndian.PutUint64(desc[20:], pixelRGBAUsage)
	return desc, nil
}

// AllocatePixelRGBA allocates Android 14 gchips linear RGBA capture buffers.
// The caller owns the returned native descriptors and must call CloseBuffers.
//
// Example: allocate four buffers for a Pixel 6a virtual display queue.
func AllocatePixelRGBA(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
	api int,
	width int32,
	height int32,
	count int,
) (_ []*Buffer, resultErr error) {
	if api != 34 {
		return nil, fmt.Errorf("gralloc4 allocator for Pixel requires Android API 34, detected %d", api)
	}
	if sm == nil || count < 1 || count > 64 {
		return nil, errors.New("invalid service manager or buffer count")
	}
	desc, err := pixelDescriptor(width, height)
	if err != nil {
		return nil, err
	}
	svc, err := sm.GetService(ctx, "android.hardware.graphics.allocator.IAllocator/default")
	if err != nil {
		return nil, fmt.Errorf("get Pixel allocator: %w", err)
	}
	req := parcel.New()
	req.WriteInterfaceToken(allocator.DescriptorIAllocator)
	req.WriteByteArray(desc)
	req.WriteInt32(int32(count))
	reply, err := svc.Transact(ctx, allocator.TransactionIAllocatorAllocate, 0, req)
	if err != nil {
		return nil, fmt.Errorf("allocate Pixel buffers: %w", err)
	}
	defer // Release unread descriptors and the transaction parcel.
	//
	// Example: reject a truncated reply without leaking its remaining FDs.
	func() { resultErr = errors.Join(resultErr, reply.Recycle()) }()
	if err = binder.ReadStatus(reply); err != nil {
		return nil, fmt.Errorf("status from Pixel allocator: %w", err)
	}
	scope := reply.BeginTypedFDDecode()
	defer scope.Finish(&resultErr)
	present, err := reply.ReadInt32()
	if err != nil || present != 1 {
		return nil, errors.Join(errors.New("invalid Pixel allocation result"), err)
	}
	stride, handles, err := readPixelAllocation(reply, count)
	if err != nil {
		return nil, err
	}
	buffers := make([]*Buffer, 0, len(handles))
	for _, h := range handles {
		buffers = append(buffers, ownBuffer(&Buffer{Handle: h, Stride: stride, Width: uint32(width), Height: uint32(height), Format: int32(gfx.PixelFormatRgba8888), Usage: pixelRGBAUsage}))
	}
	for _, b := range buffers {
		if _, err = pixelRGBALayout(b); err != nil {
			return nil, fmt.Errorf("unsupported Pixel allocation: %w", err)
		}
	}
	scope.Commit()
	return buffers, nil
}

// readPixelAllocation transfers the allocation's descriptors with error cleanup.
//
// Example: a malformed second handle closes descriptors from the first handle.
func readPixelAllocation(
	p *parcel.Parcel,
	expected int,
) (int32, []common.NativeHandle, error) {
	d := &pixelAllocationDecode{expected: expected}
	if err := p.DecodeFDSemanticOwner(d); err != nil {
		return 0, nil, err
	}
	return d.stride, d.handles, nil
}

// pixelAllocationDecode retains the descriptors of the allocation batch until delivery.
//
// Example: close the batch if a returned buffer fails layout validation.
type pixelAllocationDecode struct {
	expected int
	stride   int32
	handles  []common.NativeHandle
	owned    []int32
}

// ReleaseFDDecode closes the descriptors of a failed or discarded allocation batch.
//
// Example: reject an allocation without leaking its already received handles.
func (d *pixelAllocationDecode) ReleaseFDDecode() error {
	fds := d.owned
	d.owned = nil
	return closeGraphicBufferFDs(fds)
}

// DecodeFDs builds the allocation and releases partial state before returning an error.
//
// Example: the first handle is released if a second handle is incomplete.
func (d *pixelAllocationDecode) DecodeFDs(
	p *parcel.Parcel,
	reader parcel.SemanticFDReader,
) (resultErr error) {
	complete := false
	defer // Return partial resources on any unsuccessful exit.
	//
	// Example: release a partial batch even while a panic unwinds.
	func() {
		if !complete {
			resultErr = errors.Join(resultErr, d.ReleaseFDDecode())
		}
	}()
	d.stride, d.handles, resultErr = d.readAllocation(p, reader)
	complete = resultErr == nil
	return resultErr
}

// readAllocation parses the batch, leaving all claimed FDs with the owner.
//
// Example: read a transport reply with several native handles.
func (d *pixelAllocationDecode) readAllocation(
	p *parcel.Parcel,
	reader parcel.SemanticFDReader,
) (int32, []common.NativeHandle, error) {
	expected := d.expected
	end, err := parcel.ReadParcelableHeader(p)
	if err != nil {
		return 0, nil, err
	}
	defer parcel.SkipToParcelableEnd(p, end)
	stride, err := p.ReadInt32()
	if err != nil {
		return 0, nil, err
	}
	n, err := p.ReadInt32()
	if err != nil {
		return 0, nil, err
	}
	if n != int32(expected) {
		return 0, nil, fmt.Errorf("allocator returned %d buffers, expected %d", n, expected)
	}
	handles := make([]common.NativeHandle, 0, expected)
	for i := 0; i < expected; i++ {
		present, err := p.ReadInt32()
		if err != nil || present != 1 {
			return 0, nil, errors.Join(errors.New("invalid allocation handle"), err)
		}
		handleEnd, err := parcel.ReadParcelableHeader(p)
		if err != nil {
			return 0, nil, err
		}
		nf, err := p.ReadInt32()
		if err != nil {
			return 0, nil, err
		}
		if nf < 0 || nf > 64 {
			return 0, nil, errors.New("invalid allocation descriptor count")
		}
		h := common.NativeHandle{}
		for j := int32(0); j < nf; j++ {
			fd, err := d.readOwnedParcelDescriptor(p, reader)
			if err != nil {
				return 0, nil, err
			}
			if fd < 0 {
				return 0, nil, errors.New("null allocation descriptor")
			}
			h.Fds = append(h.Fds, fd)
		}
		ni, err := p.ReadInt32()
		if err != nil {
			return 0, nil, err
		}
		if ni < 0 || ni > 1024 {
			return 0, nil, errors.New("invalid allocation integer count")
		}
		for j := int32(0); j < ni; j++ {
			v, err := p.ReadInt32()
			if err != nil {
				return 0, nil, err
			}
			h.Ints = append(h.Ints, v)
		}
		parcel.SkipToParcelableEnd(p, handleEnd)
		handles = append(handles, h)
	}
	return stride, handles, nil
}

// CloseBuffers closes descriptors held by buffers allocated for display capture.
//
// Example: close buffers only after the frame producer and all leases have stopped.
func CloseBuffers(buffers []*Buffer) error {
	var errs []error
	for _, b := range buffers {
		if b == nil {
			continue
		}
		if err := b.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// readOwnedParcelDescriptor transfers or duplicates a ParcelFileDescriptor.
//
// Example: decoded buffers remain valid after a borrowed reply is released.
func (d *pixelAllocationDecode) readOwnedParcelDescriptor(
	p *parcel.Parcel,
	reader parcel.SemanticFDReader,
) (int32, error) {
	present, err := p.ReadInt32()
	if err != nil {
		return parcel.AbsentFileDescriptor, err
	}
	if present != 1 {
		return parcel.AbsentFileDescriptor, errors.New("null allocation descriptor")
	}
	hasComm, err := p.ReadInt32()
	if err != nil {
		return parcel.AbsentFileDescriptor, err
	}
	if hasComm != 0 && hasComm != 1 {
		return parcel.AbsentFileDescriptor, errors.New("invalid communication descriptor flag")
	}
	fd, err := reader.TakeOwnedFileDescriptor()
	if err != nil {
		return parcel.AbsentFileDescriptor, err
	}
	d.owned = append(d.owned, fd)
	if hasComm == 1 {
		comm, err := reader.TakeOwnedFileDescriptor()
		if err != nil {
			return parcel.AbsentFileDescriptor, err
		}
		if err = unix.Close(int(comm)); err != nil {
			return parcel.AbsentFileDescriptor, err
		}
	}
	return fd, nil
}
