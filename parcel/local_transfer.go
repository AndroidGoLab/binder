package parcel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
)

// RequiresBinderNamespace reports whether a registered object needs a Binder
// namespace. Ordinary bytes, inert nulls and file descriptors do not.
//
// Example: admit a local FD-only request that has no transport context.
func (p *Parcel) RequiresBinderNamespace() bool {
	for _, offset := range p.objects {
		object := p.flatLocalObject(offset)
		if object == nil {
			return true
		}
		kind := binderObjectType(binary.LittleEndian.Uint32(object))
		switch {
		case kind == binderTypeFD:
			continue
		case kind == binderTypeBinder && hasZeroFlatBinderIdentity(
			binary.LittleEndian.Uint64(object[flatBinderValueOffset:]),
			binary.LittleEndian.Uint64(object[flatBinderCookieOffset:]),
		):
			continue
		default:
			return true
		}
	}
	return false
}

// flatLocalObject returns one complete object at an authoritative offset.
//
// Example: read the type without interpreting unmarked payload bytes as objects.
func (p *Parcel) flatLocalObject(offset uint64) []byte {
	if len(p.data) < flatBinderObjectSize || offset > uint64(len(p.data)-flatBinderObjectSize) {
		return nil
	}
	return p.data[offset : offset+flatBinderObjectSize]
}

// LocalDescriptorTransfer returns a received parcel with independent, CLOEXEC
// descriptors. If there are no transferable descriptors, it returns p unchanged.
// The caller must recycle any distinct result. The source retains its ownership.
//
// Example: hand a local generated stub its own copy of an outgoing FD.
func (p *Parcel) LocalDescriptorTransfer() (*Parcel, error) {
	if p.fdDecode.depth != 0 {
		return nil, fmt.Errorf("parcel: cannot transfer a parcel during an active FD decode scope")
	}
	var received *Parcel
	for _, offset := range p.objects {
		object := p.flatLocalObject(offset)
		if object == nil || binderObjectType(binary.LittleEndian.Uint32(object)) != binderTypeFD {
			continue
		}
		if received.tracksLocalFD(int(offset)) {
			continue
		}
		word := int(offset) + flatBinderValueOffset
		receipt, tracked := p.receivedFDs[int(offset)]
		if tracked && (receipt.state != fdReceiptUnread || receipt.kind != fdReceiptFlat) {
			continue
		}
		fd := receipt.fd
		if !tracked {
			fd = int32(binary.LittleEndian.Uint32(p.data[word:]))
		}
		if err := p.duplicateLocalDescriptor(&received, int(offset), word, fd, fdReceiptFlat); err != nil {
			return nil, err
		}
	}
	for offset, receipt := range p.receivedFDs {
		if receipt.state != fdReceiptUnread {
			continue
		}
		if received.tracksLocalFD(offset) {
			continue
		}
		if err := p.duplicateLocalDescriptor(&received, offset, offset, receipt.fd, receipt.kind); err != nil {
			return nil, err
		}
	}
	if received == nil {
		return p, nil
	}
	received.binderLeases = slices.Clone(p.binderLeases)
	for _, lease := range received.binderLeases {
		lease.retain()
	}
	return received, nil
}

// tracksLocalFD reports whether the optional receive view already tracks a descriptor.
//
// Example: avoid duplicating a received flat descriptor again as offset-only data.
func (p *Parcel) tracksLocalFD(offset int) bool {
	if p == nil {
		return false
	}
	_, tracked := p.receivedFDs[offset]
	return tracked
}

// duplicateLocalDescriptor lazily creates the owned copy and unwinds on failure.
//
// Example: close earlier duplicates if a later descriptor cannot be duplicated.
func (p *Parcel) duplicateLocalDescriptor(
	received **Parcel,
	offset int,
	word int,
	fd int32,
	kind fdReceiptKind,
) error {
	dup, err := duplicateFileDescriptor(fd)
	if err != nil {
		err = fmt.Errorf("parcel: duplicate local descriptor at offset %d: %w", offset, err)
		if *received != nil {
			err = errors.Join(err, (*received).Recycle())
		}
		return err
	}
	if *received == nil {
		*received = p.newLocalReceiveView()
	}
	binary.LittleEndian.PutUint32((*received).data[word:], uint32(dup))
	(*received).receivedFDs[offset] = fdReceipt{fd: dup, kind: kind}
	return nil
}

// newLocalReceiveView copies descriptor-bearing data without taking source ownership.
//
// Example: keep a consumed descriptor marked without closing it a second time.
func (p *Parcel) newLocalReceiveView() *Parcel {
	view := *p
	view.data = slices.Clone(p.data)
	view.objects = slices.Clone(p.objects)
	view.receivedFDs = make(map[int]fdReceipt)
	for offset, receipt := range p.receivedFDs {
		if receipt.state != fdReceiptUnread {
			view.receivedFDs[offset] = receipt
		}
	}
	view.binderLeases = nil
	view.fdDecode = fdDecodeJournal{}
	view.squash = parcelSquash{}
	return &view
}
