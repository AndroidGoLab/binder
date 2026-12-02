package parcel

import (
	"context"
	"encoding/binary"
	"fmt"
)

// BinderReferenceKind identifies the representation of a strong Binder reference.
//
// Example: distinguish a non-null kernel handle zero from a null reference.
type BinderReferenceKind uint8

const (
	// BinderReferenceNull is an absent strong Binder.
	//
	// Example: serialize an omitted callback.
	BinderReferenceNull BinderReferenceKind = iota
	// BinderReferenceRemote is a kernel handle in the current namespace.
	//
	// Example: serialize a proxy to an existing service.
	BinderReferenceRemote
	// BinderReferenceLocal identifies a registered node by pointer and cookie.
	//
	// Example: serialize a stub for its publication transaction.
	BinderReferenceLocal
)

// BinderReference preserves Binder identity and its Android stability level.
// Local writes require a registered owner and a serialization context; the
// parcel retains its registration lease until Recycle. A zero stability on a
// new non-null reference selects system stability on API 34.
//
// Example: retain the level on a decoded remote Binder before reserializing it.
type BinderReference struct {
	Kind       BinderReferenceKind
	Handle     uint32
	Pointer    uintptr
	Cookie     uintptr
	Stability  StabilityLevel
	LocalOwner RegisteredLocalBinder
}

// validate checks whether a reference can be serialized in the selected format.
//
// Example: reject a local write without an owner to supply a parcel lease.
func (r BinderReference) validate(api int) error {
	if api == 29 && r.Stability != 0 {
		return fmt.Errorf("parcel: legacy Binder has stability")
	}
	switch r.Kind {
	case BinderReferenceNull:
		if r.Handle != 0 || r.Pointer != 0 || r.Cookie != 0 || r.Stability != 0 || r.LocalOwner != nil {
			return fmt.Errorf("parcel: null Binder has identity or stability")
		}
	case BinderReferenceRemote:
		if r.Pointer != 0 || r.Cookie != 0 || r.LocalOwner != nil {
			return fmt.Errorf("parcel: remote Binder has local identity")
		}
	case BinderReferenceLocal:
		if r.LocalOwner == nil || r.Handle != 0 {
			return fmt.Errorf("parcel: local Binder requires registered owner")
		}
	default:
		return fmt.Errorf("parcel: unknown Binder reference kind %d", r.Kind)
	}
	if r.Kind != BinderReferenceNull && r.Stability != StabilityUndeclared && !r.Stability.validNonNull() {
		return fmt.Errorf("parcel: invalid Binder stability %d", r.Stability)
	}
	return nil
}

// WriteBinderReference writes a strong Binder using the parcel's target API.
// API 29 uses the legacy format; all other and unknown APIs retain the
// historical modern encoding, not a guarantee of compatibility.
//
// Example: write a nullable strong reference using Android 10 framing.
func (p *Parcel) WriteBinderReference(
	ctx context.Context,
	r BinderReference,
) error {
	api := p.TargetAPILevel()
	if err := r.validate(api); err != nil {
		return err
	}
	if r.Kind == BinderReferenceLocal {
		context := p.BinderSerializationContext()
		if context == nil {
			return fmt.Errorf("parcel: local Binder requires serialization context")
		}
		identity, lease, err := context.AcquireLocalBinder(ctx, r.LocalOwner)
		if err != nil {
			if lease != nil {
				lease.Release()
			}
			return fmt.Errorf("parcel: acquire local Binder: %w", err)
		}
		if lease == nil {
			return fmt.Errorf("parcel: local Binder acquisition returned nil lease")
		}
		if identity.Pointer == 0 || identity.Cookie == 0 || (r.Pointer != 0 && r.Pointer != identity.Pointer) || (r.Cookie != 0 && r.Cookie != identity.Cookie) {
			lease.Release()
			return fmt.Errorf("parcel: invalid local Binder identity")
		}
		r.Pointer = identity.Pointer
		r.Cookie = identity.Cookie
		p.RetainBinderLease(lease)
	}
	if api == 29 {
		switch r.Kind {
		case BinderReferenceNull:
			p.WriteNullStrongBinderLegacy()
		case BinderReferenceRemote:
			p.WriteStrongBinderLegacy(r.Handle)
		case BinderReferenceLocal:
			p.WriteLocalBinderLegacy(r.Pointer, r.Cookie)
		}
	} else {
		switch r.Kind {
		case BinderReferenceNull:
			p.WriteNullStrongBinder()
		case BinderReferenceRemote:
			p.WriteStrongBinder(r.Handle)
		case BinderReferenceLocal:
			p.WriteLocalBinder(r.Pointer, r.Cookie)
		}
		level := r.Stability
		if level == StabilityUndeclared && r.Kind != BinderReferenceNull {
			level = StabilitySystem
		}
		word := uint32(level)
		switch api {
		case 31, 32:
			word = word<<stabilityWireLevelShift | stabilityWireVersion
		}
		binary.LittleEndian.PutUint32(p.data[len(p.data)-4:], word)
	}
	return nil
}

// ReadBinderReference reads a strong Binder without truncating local identities.
//
// Example: reject an object whose offset is missing from the kernel object table.
func (p *Parcel) ReadBinderReference() (BinderReference, error) {
	var r BinderReference
	api := p.TargetAPILevel()
	offset := p.Position()
	b, err := p.read(flatBinderObjectSize)
	if err != nil {
		return r, err
	}
	kind := binderObjectType(binary.LittleEndian.Uint32(b))
	value := binary.LittleEndian.Uint64(b[flatBinderValueOffset:])
	cookie := binary.LittleEndian.Uint64(b[flatBinderCookieOffset:])
	if api != 29 {
		level, e := p.ReadInt32()
		if e != nil {
			return r, fmt.Errorf("parcel: reading binder stability: %w", e)
		}
		switch api {
		case 31, 32:
			// Android 12 and 12L pack the level above the wire version.
			word := uint32(level)
			if word&((1<<stabilityWireLevelShift)-1) != stabilityWireVersion {
				return BinderReference{}, fmt.Errorf("parcel: invalid Binder stability version in %#x", word)
			}
			r.Stability = StabilityLevel(word >> stabilityWireLevelShift)
		default:
			r.Stability = StabilityLevel(level)
		}
	}
	switch kind {
	case binderTypeBinder:
		if hasZeroFlatBinderIdentity(value, cookie) {
			if r.Stability != 0 {
				return BinderReference{}, fmt.Errorf("parcel: null Binder has stability %d", r.Stability)
			}
			return r, nil
		}
		if value == 0 || cookie == 0 || uint64(uintptr(value)) != value || uint64(uintptr(cookie)) != cookie {
			return BinderReference{}, fmt.Errorf("parcel: invalid local Binder identity")
		}
		r.Kind = BinderReferenceLocal
		r.Pointer = uintptr(value)
		r.Cookie = uintptr(cookie)
	case binderTypeHandle:
		if value>>32 != 0 || cookie != 0 {
			return BinderReference{}, fmt.Errorf("parcel: invalid remote Binder identity")
		}
		r.Kind = BinderReferenceRemote
		r.Handle = uint32(value)
	default:
		return BinderReference{}, fmt.Errorf("parcel: unexpected Binder type %#x", kind)
	}
	found := false
	for _, off := range p.objects {
		if off == uint64(offset) {
			found = true
			break
		}
	}
	if !found {
		return BinderReference{}, fmt.Errorf("parcel: Binder object at offset %d missing from objects", offset)
	}
	if api != 29 && !r.Stability.validNonNull() {
		return BinderReference{}, fmt.Errorf("parcel: invalid Binder stability %d", r.Stability)
	}
	return r, nil
}
