package parcel

import (
	"fmt"
	"reflect"
)

// FDSemanticOwner decodes one stable self-owning value and releases it on rejection.
//
// Example: a capture result owns its decoded buffer and fence as a single unit.
type FDSemanticOwner interface {
	FDDecodeRelease
	// DecodeFDs builds the owner using only this invocation's immediate capability.
	// On failure the owner must dispose its partial acquisition before returning.
	//
	// Example: close a fence locally if construction of its buffer fails.
	DecodeFDs(
		p *Parcel,
		fds SemanticFDReader,
	) error
}

// SemanticFDReader permits exact immediate takes during one semantic owner's decode.
// A copied reader is usable only while that same invocation is active.
//
// Example: a native graphic buffer immediately owns each FD that it takes.
type SemanticFDReader struct {
	parcel   *Parcel
	identity uint64
}

// validFDDecodeOwner checks that the enrolled receiver is a stable nonnil pointer.
//
// Example: reject a typed-nil self owner before any receipt or journal change.
func validFDDecodeOwner(owner FDDecodeRelease) bool {
	v := reflect.ValueOf(owner)
	return v.Kind() == reflect.Pointer && !v.IsNil()
}

// DecodeFDSemanticOwner binds immediate takes to one explicit stable owner.
// A successful outermost decoder that took an owned FD is enrolled in the
// enclosing typed scope, if any. A nested owner is handed to its parent.
//
// Example: enroll a decoded capture owner once, not its individual buffer FDs.
func (p *Parcel) DecodeFDSemanticOwner(owner FDSemanticOwner) error {
	if !validFDDecodeOwner(owner) {
		return fmt.Errorf("parcel: invalid semantic FD decode owner")
	}
	d := &p.fdDecode
	parent := d.semanticScope
	before := d.semanticTaken
	borrowed := d.borrowed
	d.nextScope++
	d.semanticScope = d.nextScope
	reader := SemanticFDReader{parcel: p, identity: d.semanticScope}
	completed := false
	defer
	// Invalidate the capability and restore failed decode accounting, including on panic.
	//
	// Example: a saved reader cannot detach more descriptors after returning to a registry.
	func() {
		if d.semanticScope != reader.identity {
			return
		}
		d.semanticScope = parent
		if !completed {
			d.semanticTaken = before
			d.borrowed = borrowed
		}
	}()
	if err := owner.DecodeFDs(p, reader); err != nil {
		return err
	}
	if parent == 0 && d.semanticTaken != before {
		p.EnrollFDDecodeRelease(owner)
	}
	completed = true
	return nil
}

// activeParcel verifies that this exact semantic decode still owns the capability.
//
// Example: reject using a copied reader after its original owner returns.
func (r SemanticFDReader) activeParcel() (*Parcel, error) {
	p := r.parcel
	if p == nil || p.fdDecode.semanticScope != r.identity || r.identity == 0 {
		return nil, fmt.Errorf("parcel: semantic FD reader is no longer active")
	}
	return p, nil
}

// TakeOwnedFileDescriptor takes an exact receipt or duplicates trusted borrowed data.
//
// Example: give a completed fence its own descriptor without enrolling the raw FD.
func (r SemanticFDReader) TakeOwnedFileDescriptor() (int32, error) {
	fd, transferred, err := r.TakeFileDescriptorWithOwnership()
	if err != nil {
		return AbsentFileDescriptor, err
	}
	if transferred {
		return fd, nil
	}
	dup, err := duplicateFileDescriptor(fd)
	if err != nil {
		return AbsentFileDescriptor, fmt.Errorf("parcel: duplicate borrowed file descriptor: %w", err)
	}
	r.parcel.fdDecode.semanticTaken++
	return dup, nil
}

// TakeFileDescriptorWithOwnership takes a receive receipt or reports trusted borrowing.
//
// Example: a standalone buffer leaves borrowed descriptors with their sender.
func (r SemanticFDReader) TakeFileDescriptorWithOwnership() (int32, bool, error) {
	p, err := r.activeParcel()
	if err != nil {
		return AbsentFileDescriptor, false, err
	}
	fd, err := p.readFileDescriptor(p.strictFDReadMode(fdReadStrict))
	if err != nil {
		return AbsentFileDescriptor, false, err
	}
	transferred := p.receivedFDs != nil
	if transferred {
		p.fdDecode.semanticTaken++
	}
	return fd, transferred, nil
}

// TakeParcelFileDescriptor takes an immediate PFD with its normal null/comm semantics.
//
// Example: acquire a nullable descriptor for an explicitly self-owning Parcelable.
func (r SemanticFDReader) TakeParcelFileDescriptor() (int32, error) {
	p, err := r.activeParcel()
	if err != nil {
		return AbsentFileDescriptor, err
	}
	fd, err := p.readParcelFileDescriptor(p.strictFDReadMode(fdReadStrict))
	if err == nil && fd != AbsentFileDescriptor && p.receivedFDs != nil {
		p.fdDecode.semanticTaken++
	}
	return fd, err
}
