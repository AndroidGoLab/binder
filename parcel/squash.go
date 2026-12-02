package parcel

import (
	"fmt"
	"math"
)

// parcelSquash tracks Java's relative-body references for this Parcel only.
//
// Example: two fields can refer to the same previously decoded ApplicationInfo.
type parcelSquash struct {
	writing bool
	written map[Parcelable]int
	read    map[int]squashedValue
}

// squashedValue couples a decoded identity to any provisional resource group.
//
// Example: refuse a back-reference after the underlying descriptor is disposed.
type squashedValue struct {
	value    Parcelable
	group    *fdDecodeGroupBody
	borrowed bool
}

// EnableSquashing begins an identity-preserving write scope and returns its previous state.
//
// Example: defer RestoreSquashing after beginning a PackageInfo body.
func (p *Parcel) EnableSquashing() bool {
	previous := p.squash.writing
	p.squash.writing = true
	return previous
}

// RestoreSquashing restores the previous write scope.
//
// Example: returning from the outer aggregate releases prior object references.
func (p *Parcel) RestoreSquashing(previous bool) {
	p.squash.writing = previous
	if !previous {
		p.squash.written = nil
	}
}

// WriteSquashMarker writes a body marker and reports whether to omit a repeated body.
// Distinct values with equal contents retain separate identities.
//
// Example: the second occurrence of one pointer writes a backward offset.
func WriteSquashMarker[T any, PT interface {
	*T
	Parcelable
}](
	p *Parcel,
	value PT,
) (bool, error) {
	if p.squash.writing {
		body := len(p.data) + 4
		if previous, ok := p.squash.written[value]; ok {
			offset := body - previous
			if offset < 4 || offset > math.MaxInt32 || offset%4 != 0 {
				return false, fmt.Errorf("parcel: invalid squash write offset %d", offset)
			}
			p.WriteInt32(int32(offset))
			return true, nil
		}
		if p.squash.written == nil {
			p.squash.written = make(map[Parcelable]int)
		}
		p.squash.written[value] = body
	}
	p.WriteInt32(0)
	return false, nil
}

// SquashBodyReader decodes the marker-free body owned by a concrete Parcelable.
//
// Example: a generated ApplicationInfo reader decodes fields only after Parcel resolves the marker.
type SquashBodyReader[PT Parcelable] interface {
	// ReadUnsquashed reads fields into the destination without consuming a squash marker.
	//
	// Example: an inline body is read once before its identity is cached.
	ReadUnsquashed(
		destination PT,
		p *Parcel,
	) error
}

// ReadSquashed resolves an exact prior body identity or decodes and remembers a fresh body.
//
// Example: an inline ApplicationInfo can share an earlier typed ApplicationInfo pointer.
func ReadSquashed[T any, PT interface {
	*T
	Parcelable
}](
	p *Parcel,
	destination PT,
	reader SquashBodyReader[PT],
) (_ PT, err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	offset, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	body := p.Position()
	if offset != 0 {
		priorBody := body - int(offset)
		entry := p.squash.read[priorBody]
		prior, ok := entry.value.(PT)
		if offset < 4 || offset%4 != 0 || !ok {
			return nil, fmt.Errorf("parcel: invalid squash read offset %d at %d", offset, body-4)
		}
		if err := entry.retainFDs(p); err != nil {
			return nil, fmt.Errorf("parcel: squash offset %d: %w", offset, err)
		}
		scope.Commit()
		return prior, nil
	}
	if destination == nil {
		destination = new(T)
	}
	mark := p.markFDDecode()
	if err := reader.ReadUnsquashed(destination, p); err != nil {
		return nil, err
	}
	if p.squash.read == nil {
		p.squash.read = make(map[int]squashedValue)
	}
	var group *fdDecodeGroupBody
	if hold := p.groupFDDecode(mark); hold != nil {
		group = hold.body
	}
	p.squash.read[body] = squashedValue{
		value:    destination,
		group:    group,
		borrowed: p.fdDecode.borrowed != mark.borrowed,
	}
	scope.Commit()
	return destination, nil
}

// retainFDs joins provisional aliases, preserves published ones without a new owner,
// and refuses disposed or insufficiently proven identities.
//
// Example: a later standalone read can alias an already delivered received value.
func (s squashedValue) retainFDs(p *Parcel) error {
	if s.borrowed && p.requiresFDCustody() {
		return fmt.Errorf("borrowed descriptor cannot establish received provenance")
	}
	if _, err := s.group.share(p); err != nil {
		return err
	}
	if s.borrowed {
		p.fdDecode.borrowed++
	}
	return nil
}
