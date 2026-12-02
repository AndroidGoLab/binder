package parcel

import (
	"errors"
	"fmt"
)

// fdSemanticChildInstaller selects a child slot on the active semantic owner.
//
// Example: install a decoded graphic buffer in one of a capture's owned fields.
type fdSemanticChildInstaller[Field ~uint8, View any] interface {
	// InstallFDChild validates the field before changing it and does no fallible work after installation.
	//
	// Example: reject an occupied gain map while pending custody still belongs to the decoder.
	InstallFDChild(Field, View) error
}

// fdSemanticChildViewer projects a completed child without transferring its cleanup authority.
//
// Example: expose a result-only GraphicBuffer view to its active capture owner.
type fdSemanticChildViewer[View any] interface {
	// FDChildView returns the completed result without changing pending acquisition state.
	//
	// Example: wrap the existing buffer rather than decoding another one.
	FDChildView() View
}

// semanticFDChild identifies an unresolved completed child of a single parent invocation.
//
// Example: multiple copies of the capability share just one pending release.
type semanticFDChild struct {
	parent  SemanticFDReader
	pending *pendingFDChild
}

// pendingFDChild keeps custody until the parent adopts it or it is released.
//
// Example: a decode that panics with an unresolved child still releases it.
type pendingFDChild struct {
	owner          FDSemanticOwner
	took, borrowed bool
	next           *pendingFDChild
	adopting       bool
}

// DecodeChild stages a child under this exact parent without transferring its custody.
//
// Example: decode a buffer then adopt it into a capture or explicitly discard it.
func (r SemanticFDReader) DecodeChild(owner FDSemanticOwner) (semanticFDChild, error) {
	p, err := r.activeParcel()
	if err != nil {
		return semanticFDChild{}, err
	}
	took, borrowed, err := p.decodeFDSemanticOwner(owner, true)
	if err != nil {
		return semanticFDChild{}, err
	}
	if _, err := r.activeParcel(); err != nil {
		return semanticFDChild{}, errors.Join(err, owner.ReleaseFDDecode())
	}
	d := &p.fdDecode
	child := &pendingFDChild{owner: owner, took: took, borrowed: borrowed, next: d.semanticChildren}
	d.semanticChildren = child
	return semanticFDChild{parent: r, pending: child}, nil
}

// AdoptFDChild installs the pending child into an owning field of its exact active parent.
//
// Example: select a capture buffer field without passing the capture or an independent destination.
func AdoptFDChild[Field ~uint8, View any](
	c semanticFDChild,
	field Field,
) error {
	p, err := c.activeParcel()
	if err != nil {
		return err
	}
	installer, ok := p.fdDecode.semanticOwner.(fdSemanticChildInstaller[Field, View])
	if !ok {
		return fmt.Errorf("parcel: active semantic owner cannot install this child field")
	}
	child := c.pending
	viewer, ok := child.owner.(fdSemanticChildViewer[View])
	if !ok {
		return fmt.Errorf("parcel: pending semantic child has the wrong type for this field")
	}
	child.adopting = true
	defer // Restore the pending identity when installation rejects or unwinds.
	//
	// Example: only pending cleanup retains authority if a field selector is rejected.
	func() { child.adopting = false }()
	if err := installer.InstallFDChild(field, viewer.FDChildView()); err != nil {
		return err
	}
	child.owner = nil
	if child.took {
		p.fdDecode.semanticTaken++
	}
	if child.borrowed {
		p.fdDecode.borrowed++
	}
	return nil
}

// Discard retires the pending child before releasing it, so a failed close cannot be retried through a copy.
//
// Example: release a decoded buffer that will not appear in the published capture.
func (c semanticFDChild) Discard() error {
	if _, err := c.activeParcel(); err != nil {
		return err
	}
	return c.pending.release()
}

// activeParcel verifies the exact still-active parent and unresolved child.
//
// Example: a saved child cannot be adopted during a different decode invocation.
func (c semanticFDChild) activeParcel() (*Parcel, error) {
	p, err := c.parent.activeParcel()
	if err != nil {
		return nil, err
	}
	if c.pending == nil || c.pending.owner == nil || c.pending.adopting {
		return nil, fmt.Errorf("parcel: semantic FD child already resolved")
	}
	return p, nil
}

// release consumes pending custody before running the child's release.
//
// Example: unwinding a rejected parent cannot close a discarded child twice.
func (c *pendingFDChild) release() error {
	owner := c.owner
	c.owner = nil
	return owner.ReleaseFDDecode()
}
