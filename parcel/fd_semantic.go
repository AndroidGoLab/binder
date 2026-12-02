package parcel

import (
	"errors"
	"fmt"
	"reflect"
)

// FDSemanticOwner decodes one stable self-owning value and releases it on rejection.
//
// Example: a capture result owns its decoded buffer and fence as a single unit.
type FDSemanticOwner interface {
	// ReleaseFDDecode closes the resource without publishing it.
	//
	// Example: release a capture result rejected by a later outer field.
	ReleaseFDDecode() error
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
func validFDDecodeOwner(owner FDSemanticOwner) bool {
	v := reflect.ValueOf(owner)
	return v.Kind() == reflect.Pointer && !v.IsNil()
}

// DecodeFDSemanticOwner binds immediate takes to one explicit stable top-level owner.
// Enclosing typed custody enrolls a single completed owning value, never its raw children.
//
// Example: enroll a decoded capture owner once, not its individual buffer FDs.
func (p *Parcel) DecodeFDSemanticOwner(owner FDSemanticOwner) error {
	if p.fdDecode.semanticScope != 0 {
		return fmt.Errorf("parcel: nested semantic FD decoder requires explicit child resolution")
	}
	took, _, err := p.decodeFDSemanticOwner(owner, false)
	if err == nil && took {
		p.enrollFDDecodeRelease(owner)
	}
	return err
}

// decodeFDSemanticOwner isolates a single invocation's ownership accounting and pending children.
//
// Example: a discarded nested buffer does not make its parent own a descriptor.
func (p *Parcel) decodeFDSemanticOwner(
	owner FDSemanticOwner,
	nested bool,
) (took, borrowedFD bool, err error) {
	if !validFDDecodeOwner(owner) {
		return false, false, fmt.Errorf("parcel: invalid semantic FD decode owner")
	}
	d := &p.fdDecode
	parent := d.semanticScope
	parentOwner := d.semanticOwner
	d.semanticOwner = owner
	parentChildren := d.semanticChildren
	d.semanticChildren = nil
	before := d.semanticTaken
	borrowed := d.borrowed
	d.nextScope++
	d.semanticScope = d.nextScope
	reader := SemanticFDReader{parcel: p, identity: d.semanticScope}
	completed := false
	var errs []error
	defer
	// Invalidate the capability, release unresolved children and restore failed decode accounting, including on panic.
	//
	// Example: a saved reader cannot detach more descriptors after returning to a registry.
	func() {
		var children *pendingFDChild
		if d.semanticScope == reader.identity {
			children = d.semanticChildren
			d.semanticScope = parent
			d.semanticOwner = parentOwner
			d.semanticChildren = parentChildren
			d.semanticTaken = before
			if !completed || nested {
				d.borrowed = borrowed
			}
		}
		for child := children; child != nil; child = child.next {
			if child.owner == nil {
				continue
			}
			cleanupErr := child.release()
			if cleanupErr == nil {
				continue
			}
			if len(errs) == 0 && err != nil {
				errs = append(errs, err)
			}
			errs = append(errs, cleanupErr)
		}
		if len(errs) != 0 {
			err = errors.Join(errs...)
		}
	}()
	if err := owner.DecodeFDs(p, reader); err != nil {
		return false, false, err
	}
	for child := d.semanticChildren; child != nil; child = child.next {
		if child.owner == nil {
			continue
		}
		err := fmt.Errorf("parcel: semantic FD child not adopted or discarded")
		if d.semanticTaken == before {
			return false, false, err
		}
		if cleanupErr := owner.ReleaseFDDecode(); cleanupErr != nil {
			errs = append(errs, err, cleanupErr)
		}
		return false, false, err
	}
	completed = true
	return d.semanticTaken != before, d.borrowed != borrowed, nil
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

// TakeOwnedParcelFileDescriptor returns an owned primary, or the absent sentinel when framing allows null.
//
// Example: own the primary of a borrowed PFD without duplicating its communication channel.
func (r SemanticFDReader) TakeOwnedParcelFileDescriptor(framing ParcelFileDescriptorFraming) (int32, error) {
	p, err := r.activeParcel()
	if err != nil {
		return AbsentFileDescriptor, err
	}
	fd, err := p.readParcelFileDescriptor(p.strictFDReadMode(fdReadStrict), framing)
	if err != nil || fd == AbsentFileDescriptor {
		return fd, err
	}
	if p.receivedFDs == nil {
		fd, err = duplicateFileDescriptor(fd)
		if err != nil {
			return AbsentFileDescriptor, fmt.Errorf("parcel: duplicate borrowed PFD primary: %w", err)
		}
	}
	p.fdDecode.semanticTaken++
	return fd, nil
}
