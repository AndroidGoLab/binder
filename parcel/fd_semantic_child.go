package parcel

import (
	"errors"
	"fmt"
	"reflect"
)

// FDSemanticChildAdopter installs a completed child in its parent's owning field; the handoff must not fail or panic.
//
// Example: install a decoded graphic buffer in the capture that will release it.
type FDSemanticChildAdopter interface {
	AdoptFDChild(FDSemanticOwner)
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

// Adopt installs the child in its parent's owning field, then retires the shared pending identity.
//
// Example: hand pending buffer cleanup to the capture that stores the buffer.
func (c semanticFDChild) Adopt(destination FDSemanticChildAdopter) error {
	p, err := c.activeParcel()
	if err != nil {
		return err
	}
	v := reflect.ValueOf(destination)
	if !v.IsValid() || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return fmt.Errorf("parcel: invalid semantic FD child destination")
	}
	child := c.pending
	child.adopting = true
	defer func() { child.adopting = false }()
	destination.AdoptFDChild(child.owner)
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
