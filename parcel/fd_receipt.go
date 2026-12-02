package parcel

import "fmt"

// fdReceiptState describes which owner may settle one received descriptor.
//
// Example: an immediate take cannot consume a reserved typed claim.
type fdReceiptState uint8

const (
	// fdReceiptUnread belongs to the source parcel.
	//
	// Example: Close disposes an unread descriptor.
	fdReceiptUnread fdReceiptState = iota
	// fdReceiptReserved belongs to the active decode journal.
	//
	// Example: a later nested error closes a provisional claim.
	fdReceiptReserved
	// fdReceiptDelivered belongs to an immediate or committed consumer.
	//
	// Example: Parcel Close must not touch the delivered descriptor.
	fdReceiptDelivered
	// fdReceiptDisposed records that cleanup has already attempted the close.
	//
	// Example: never retry a close on a descriptor number now used elsewhere.
	fdReceiptDisposed
)

// fdReceiptKind records the transport metadata that supplied the descriptor.
//
// Example: an HIDL offset-only receipt does not authorize an AIDL flat claim.
type fdReceiptKind uint8

const (
	// fdReceiptFlat identifies a descriptor carried by a flat binder object.
	//
	// Example: claim a normal typed AIDL descriptor reply.
	fdReceiptFlat fdReceiptKind = iota
	// fdReceiptOffset identifies an offset-only descriptor such as a HIDL FDA entry.
	//
	// Example: allow an HIDL reader to take an element by absolute offset.
	fdReceiptOffset
)

// fdReceipt binds the exact descriptor number and metadata kind to its custody state.
//
// Example: typed claims require the unread flat receipt at their own cursor offset.
type fdReceipt struct {
	fd    int32
	kind  fdReceiptKind
	state fdReceiptState
}

// fdReadMode distinguishes borrowing, immediate strict claims and provisional typed claims.
//
// Example: a native owner takes custody immediately instead of enrolling each child FD.
type fdReadMode uint8

const (
	// fdReadImmediate preserves bare Parcel borrow and immediate receive behavior.
	//
	// Example: read a descriptor from a trusted borrowed parcel.
	fdReadImmediate fdReadMode = iota
	// fdReadStrict takes one exactly matching flat transport receipt.
	//
	// Example: deliver an actual received fence to a native composite owner.
	fdReadStrict
	// fdReadProvisional reserves a live receipt until the typed scope finishes.
	//
	// Example: a generated method rolls back its descriptor on a later decode error.
	fdReadProvisional
)

// strictFDReadMode chooses exact provenance whenever a typed RPC is active or received metadata exists.
//
// Example: a trusted standalone decode can retain borrowing while RPC cannot.
func (p *Parcel) strictFDReadMode(mode fdReadMode) fdReadMode {
	if p.fdDecode.strict != 0 || p.receivedFDs != nil {
		return mode
	}
	return fdReadImmediate
}

// disposeFDReceipt settles custody before an attempted close.
//
// Example: neither Recycle nor another scope may close the same FD twice.
func (p *Parcel) disposeFDReceipt(offset int) error {
	r := p.receivedFDs[offset]
	r.state = fdReceiptDisposed
	p.receivedFDs[offset] = r
	if err := closeFileDescriptor(r.fd); err != nil {
		return fmt.Errorf("parcel: close descriptor receipt at offset %d: %w", offset, err)
	}
	return nil
}

// ReadTypedFileDescriptor reads a flat FD under the active typed decode scope.
//
// Example: reserve a generated argument until just before invoking the implementation.
func (p *Parcel) ReadTypedFileDescriptor() (int32, error) {
	if p.fdDecode.depth == 0 {
		return AbsentFileDescriptor, fmt.Errorf("parcel: typed FD read requires a decode scope")
	}
	fd, err := p.readFileDescriptor(p.strictFDReadMode(fdReadProvisional))
	if err != nil {
		return AbsentFileDescriptor, err
	}
	return fd, nil
}

// ReadTypedParcelFileDescriptor reserves a PFD or decodes its explicit null.
//
// Example: return the absent sentinel on a decoded null without reserving any receipt.
func (p *Parcel) ReadTypedParcelFileDescriptor() (int32, error) {
	if p.fdDecode.depth == 0 {
		return AbsentFileDescriptor, fmt.Errorf("parcel: typed PFD read requires a decode scope")
	}
	return p.readParcelFileDescriptor(p.strictFDReadMode(fdReadProvisional))
}

// TakeOwnedFileDescriptor immediately hands one FD to a semantic owner.
// Typed RPC requires exact received provenance; trusted standalone borrowing duplicates.
//
// Example: an owned fence closes its FD if native construction fails before enrollment.
func (p *Parcel) TakeOwnedFileDescriptor() (int32, error) {
	if p.fdDecode.strict == 0 {
		return p.ReadOwnedFileDescriptor()
	}
	fd, err := p.readFileDescriptor(fdReadStrict)
	if err != nil {
		return AbsentFileDescriptor, err
	}
	return fd, nil
}

// TakeParcelFileDescriptor immediately hands a PFD to a semantic owner.
//
// Example: an owned handwritten parcelable enrolls only its completed value.
func (p *Parcel) TakeParcelFileDescriptor() (int32, error) {
	mode := fdReadImmediate
	if p.fdDecode.strict != 0 {
		mode = fdReadStrict
	}
	return p.readParcelFileDescriptor(mode)
}

// TakeFileDescriptorWithOwnership transfers exact typed receipts or preserves standalone borrowing.
//
// Example: a buffer owner closes transferred FDs but leaves standalone borrowed FDs alone.
func (p *Parcel) TakeFileDescriptorWithOwnership() (int32, bool, error) {
	if p.fdDecode.strict == 0 {
		return p.ReadFileDescriptorWithOwnership()
	}
	fd, err := p.readFileDescriptor(fdReadStrict)
	if err != nil {
		return AbsentFileDescriptor, false, err
	}
	return fd, true, nil
}
