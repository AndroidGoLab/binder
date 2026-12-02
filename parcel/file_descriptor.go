package parcel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

const (
	// AbsentFileDescriptor denotes no received descriptor.
	//
	// Example: return it for a null ParcelFileDescriptor or a failed typed reply.
	AbsentFileDescriptor int32 = -1
)

// ReplyFileDescriptor holds a scalar FD provisionally during typed reply decoding.
// The zero value has not read a descriptor, and each slot reads at most once.
//
// Example: defer Finalize before decoding a descriptor followed by an out Bundle.
type ReplyFileDescriptor struct {
	fd   int32
	read bool
}

// ReadRaw acquires a received raw descriptor without duplicating a borrowed number.
//
// Example: stage a generated FileDescriptor return until later fields decode.
func (s *ReplyFileDescriptor) ReadRaw(p *Parcel) error {
	fd, err := p.readFileDescriptor(fdReadStrict)
	if err != nil {
		return err
	}
	s.fd, s.read = fd, true
	return nil
}

// ReadParcelable acquires a received ParcelFileDescriptor or stages its null value.
//
// Example: a null PFD succeeds without acquiring a descriptor.
func (s *ReplyFileDescriptor) ReadParcelable(p *Parcel) error {
	fd, err := p.readParcelFileDescriptor(fdReadStrict)
	if err != nil {
		return err
	}
	s.fd, s.read = fd, true
	return nil
}

// Finalize commits a decoded field on success or closes its acquisition on failure.
// An omitted field leaves the output unchanged, including caller-owned inout input.
//
// Example: defer Finalize with the generated method's named output and error.
func (s *ReplyFileDescriptor) Finalize(
	output *int32,
	replyErr *error,
) {
	if !s.read {
		return
	}
	s.read = false
	if *replyErr == nil {
		*output = s.fd
		return
	}
	if s.fd == AbsentFileDescriptor {
		return
	}
	if err := closeFileDescriptor(s.fd); err != nil {
		*replyErr = errors.Join(*replyErr, fmt.Errorf("parcel: closing uncommitted reply descriptor: %w", err))
	}
}

// FromReceivedBytes takes ownership of flat file descriptors identified by objects
// and descriptors at the supplied absolute data offsets.
// Successful descriptor reads or takes transfer ownership to the caller; Close
// releases descriptors that were never read. Other constructors borrow descriptors.
//
// Example: dispatch an incoming Binder callback and defer its parcel's Close.
func FromReceivedBytes(
	data []byte,
	objects []uint64,
	fdOffsets ...int,
) *Parcel {
	p := FromBytesWithObjects(data, objects)
	p.receivedFDs = make(map[int]fdReceipt)
	for _, offset := range objects {
		if len(data) < flatBinderObjectSize || offset > uint64(len(data)-flatBinderObjectSize) {
			continue
		}
		if binderObjectType(binary.LittleEndian.Uint32(data[offset:])) != binderTypeFD {
			continue
		}
		fd := int32(binary.LittleEndian.Uint32(data[offset+flatBinderValueOffset:]))
		if fd < 0 {
			continue
		}
		p.receivedFDs[int(offset)] = fdReceipt{fd: fd, kind: fdReceiptFlat}
	}
	for _, offset := range fdOffsets {
		if offset < 0 || offset > len(data)-4 {
			continue
		}
		if _, flat := p.receivedFDs[offset]; flat {
			continue
		}
		fd := int32(binary.LittleEndian.Uint32(data[offset:]))
		if fd >= 0 {
			p.receivedFDs[offset] = fdReceipt{fd: fd, kind: fdReceiptOffset}
		}
	}
	return p
}

// TakeReceivedFileDescriptor transfers a received descriptor at an absolute data offset.
//
// Example: take one descriptor item from a received HIDL native handle.
func (p *Parcel) TakeReceivedFileDescriptor(offset int) (int32, error) {
	r, ok := p.receivedFDs[offset]
	if !ok || r.state != fdReceiptUnread {
		return 0, fmt.Errorf("parcel: no unclaimed received file descriptor at offset %d", offset)
	}
	r.state = fdReceiptDelivered
	p.receivedFDs[offset] = r
	return r.fd, nil
}

// Close releases unread received file descriptors, preserving transferred descriptors.
// Repeated calls do not close descriptors again. Borrowed parcels own no descriptors.
//
// Example: release a malformed incoming callback's buffer and fence descriptors.
func (p *Parcel) Close() error {
	var errs []error
	for offset, receipt := range p.receivedFDs {
		if receipt.state != fdReceiptUnread {
			continue
		}
		if err := p.disposeFDReceipt(offset); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// closeFileDescriptor closes one transferred descriptor without retaining a finalizer.
//
// Example: discard an unused ParcelFileDescriptor communication channel.
func closeFileDescriptor(fd int32) error {
	return os.NewFile(uintptr(fd), "binder descriptor").Close()
}

// WriteFileDescriptor writes a flat_binder_object with type BINDER_TYPE_FD
// containing the given file descriptor.
func (p *Parcel) WriteFileDescriptor(
	fd int32,
) {
	offset := uint64(p.Len())
	p.objects = append(p.objects, offset)

	buf := p.grow(flatBinderObjectSize)

	// type (uint32, offset 0)
	binary.LittleEndian.PutUint32(buf[0:], uint32(binderTypeFD))

	// flags (uint32, offset 4)
	binary.LittleEndian.PutUint32(buf[4:], uint32(binderFlagsAcceptFDs))

	// handle/fd (uint32, offset 8)
	binary.LittleEndian.PutUint32(buf[flatBinderValueOffset:], uint32(fd))

	// pad (uint32, offset 12)
	binary.LittleEndian.PutUint32(buf[12:], 0)

	// cookie (uint64, offset 16)
	binary.LittleEndian.PutUint64(buf[flatBinderCookieOffset:], 0)
}

// ReadFileDescriptor reads a flat_binder_object with type BINDER_TYPE_FD.
// It transfers received descriptors and returns borrowed descriptors unchanged.
//
// Example: decode an incoming Binder descriptor for the caller to close.
func (p *Parcel) ReadFileDescriptor() (int32, error) {
	return p.readFileDescriptor(fdReadImmediate)
}

// readFileDescriptor reads a flat FD and transitions the matching receipt, if present.
//
// Example: reserve a typed acquisition without lending it to another reader.
func (p *Parcel) readFileDescriptor(mode fdReadMode) (int32, error) {
	if mode != fdReadImmediate && p.receivedFDs == nil {
		return AbsentFileDescriptor, fmt.Errorf("parcel: typed file descriptor was not received")
	}
	offset := p.Position()
	b, err := p.read(flatBinderObjectSize)
	if err != nil {
		return 0, err
	}

	objType := binderObjectType(binary.LittleEndian.Uint32(b[0:]))
	if objType != binderTypeFD {
		return 0, fmt.Errorf("parcel: expected binder FD type %#x, got %#x", binderTypeFD, objType)
	}

	fd := int32(binary.LittleEndian.Uint32(b[flatBinderValueOffset:]))
	if fd < 0 {
		return 0, fmt.Errorf("parcel: invalid file descriptor: %d", fd)
	}
	if p.receivedFDs == nil {
		return fd, nil
	}
	r, ok := p.receivedFDs[offset]
	if !ok {
		return 0, fmt.Errorf("parcel: file descriptor at offset %d is not a received object", offset)
	}
	if r.state != fdReceiptUnread {
		return 0, fmt.Errorf("parcel: file descriptor at offset %d was already claimed", offset)
	}
	if mode != fdReadImmediate && (r.kind != fdReceiptFlat || r.fd != fd) {
		return AbsentFileDescriptor, fmt.Errorf("parcel: typed file descriptor differs from flat received ownership at offset %d", offset)
	}
	r.state = fdReceiptDelivered
	if mode == fdReadProvisional {
		r.state = fdReceiptReserved
		p.fdDecode.actions = append(p.fdDecode.actions, fdDecodeAction{offset: offset})
	}
	p.receivedFDs[offset] = r
	return fd, nil
}

// ReadFileDescriptorWithOwnership reports whether the descriptor was transferred
// from a received parcel. Borrowed parcels retain ownership of the descriptor.
//
// Example: close transferred descriptors if a containing object fails to decode.
func (p *Parcel) ReadFileDescriptorWithOwnership() (int32, bool, error) {
	fd, err := p.ReadFileDescriptor()
	if err != nil {
		return 0, false, err
	}
	return fd, p.receivedFDs != nil, nil
}

// ReadOwnedFileDescriptor returns a descriptor owned by the caller. Received
// descriptors transfer from the parcel; borrowed descriptors are duplicated.
//
// Example: decode a resource that can be closed independently of its parcel.
func (p *Parcel) ReadOwnedFileDescriptor() (int32, error) {
	fd, transferred, err := p.ReadFileDescriptorWithOwnership()
	if err != nil {
		return 0, err
	}
	if transferred {
		return fd, nil
	}
	dup, err := duplicateFileDescriptor(fd)
	if err != nil {
		return 0, fmt.Errorf("parcel: duplicate borrowed file descriptor: %w", err)
	}
	return dup, nil
}

// WriteParcelFileDescriptor writes a ParcelFileDescriptor (AIDL type) to
// the parcel. The wire format matches Android's NDK serialization:
//
//	int32(1)   - non-null indicator (from AParcel_writeParcelFileDescriptor)
//	int32(0)   - hasComm flag (from Parcel::writeParcelFileDescriptor)
//	FD object  - flat_binder_object with BINDER_TYPE_FD
//
// A negative fd writes int32(0) as the null indicator (no further data).
func (p *Parcel) WriteParcelFileDescriptor(
	fd int32,
) {
	if fd < 0 {
		p.WriteInt32(0) // null ParcelFileDescriptor
		return
	}
	p.WriteInt32(1) // non-null indicator
	p.WriteInt32(0) // hasComm = 0 (no communication channel)
	p.WriteFileDescriptor(fd)
}

// ReadParcelFileDescriptor reads a ParcelFileDescriptor (AIDL type) from
// the parcel. The wire format matches Android's NDK deserialization:
//
//	int32      - null indicator (0 = null, non-zero = non-null)
//	int32      - hasComm flag (from Parcel::readParcelFileDescriptor)
//	FD object  - flat_binder_object with BINDER_TYPE_FD
//
// Returns -1 for a null ParcelFileDescriptor.
//
// Example: read a descriptor supplied by a remote service.
func (p *Parcel) ReadParcelFileDescriptor() (int32, error) {
	return p.readParcelFileDescriptor(fdReadImmediate)
}

// readParcelFileDescriptor decodes a PFD using the selected receipt ownership mode.
//
// Example: clean up a communication FD without ever publishing it.
func (p *Parcel) readParcelFileDescriptor(mode fdReadMode) (_fd int32, _err error) {
	nullInd, err := p.ReadInt32()
	if err != nil {
		return AbsentFileDescriptor, fmt.Errorf("parcel: reading ParcelFileDescriptor null indicator: %w", err)
	}
	if nullInd == 0 {
		return AbsentFileDescriptor, nil
	}
	if mode != fdReadImmediate && p.receivedFDs == nil {
		return AbsentFileDescriptor, fmt.Errorf("parcel: typed reply ParcelFileDescriptor was not received")
	}

	// Read the hasComm flag (Parcel::readParcelFileDescriptor reads an
	// int32 that indicates whether a communication channel FD follows).
	hasComm, err := p.ReadInt32()
	if err != nil {
		return AbsentFileDescriptor, fmt.Errorf("parcel: reading ParcelFileDescriptor hasComm: %w", err)
	}

	primaryOffset := p.Position()
	primaryAction := len(p.fdDecode.actions)
	_, ownsPrimary := p.receivedFDs[primaryOffset]
	fd, err := p.readFileDescriptor(mode)
	if err != nil {
		return AbsentFileDescriptor, err
	}
	defer // Release an acquired primary descriptor if later decoding fails.
	//
	// Example: a missing communication descriptor closes the received primary.
	func() {
		if _err == nil || !ownsPrimary {
			return
		}
		if mode == fdReadProvisional {
			_err = errors.Join(_err, p.rollbackFDActionsSince(primaryAction))
			return
		}
		_err = errors.Join(_err, p.disposeFDReceipt(primaryOffset))
	}()

	if hasComm == 0 {
		return fd, nil
	}
	// Received communication channels are not returned to the caller.
	// Borrowed parcels retain their existing descriptor ownership semantics.
	commOffset := p.Position()
	_, ownsComm := p.receivedFDs[commOffset]
	commMode := mode
	if mode == fdReadProvisional {
		commMode = fdReadStrict
	}
	_, err = p.readFileDescriptor(commMode)
	if err != nil {
		return AbsentFileDescriptor, fmt.Errorf("parcel: reading ParcelFileDescriptor comm FD: %w", err)
	}
	if !ownsComm {
		return fd, nil
	}
	if err := p.disposeFDReceipt(commOffset); err != nil {
		return AbsentFileDescriptor, fmt.Errorf("parcel: closing ParcelFileDescriptor comm FD: %w", err)
	}

	return fd, nil
}
