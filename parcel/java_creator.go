package parcel

import (
	"context"
	"fmt"
)

// JavaListFraming distinguishes the three Java Parcel list contracts.
//
// Example: TypedCreatorList uses a presence word rather than a class name.
type JavaListFraming uint8

const (
	// TypedCreatorList identifies Parcel.writeTypedList.
	//
	// Example: recursive SharedLibraryInfo dependencies have typed markers.
	TypedCreatorList JavaListFraming = iota
	// NamedCreatorList identifies Parcel.writeParcelableList.
	//
	// Example: optional VersionedPackage entries carry class strings.
	NamedCreatorList
	// ValueCreatorList identifies Parcel.writeList with Parcelable values.
	//
	// Example: required VersionedPackage entries carry tag and size before the class.
	ValueCreatorList
)

// WriteNamedCreator writes one class-named Java Parcelable without a value tag.
//
// Example: a missing declaring package writes a null String16.
func WriteNamedCreator[T any, PT interface {
	*T
	Parcelable
}](
	ctx context.Context,
	p *Parcel,
	class string,
	value PT,
) error {
	if value == nil {
		p.WriteNullableString16(nil)
		return nil
	}
	p.WriteString16(class)
	return value.MarshalParcel(ctx, p)
}

// ReadNamedCreator checks the exact class before starting its unframed body.
//
// Example: an unknown declaring class fails without reading its body.
func ReadNamedCreator[T any, PT interface {
	*T
	Parcelable
}](
	p *Parcel,
	class string,
) (_ PT, err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	name, err := p.ReadNullableString16()
	if err != nil || name == nil {
		return nil, err
	}
	if *name != class {
		return nil, fmt.Errorf("parcel: creator %q, want %q: %w", *name, class, ErrIncompleteCodec)
	}
	v := PT(new(T))
	if err := v.UnmarshalParcel(p); err != nil {
		return nil, err
	}
	scope.Commit()
	return v, nil
}

// WriteJavaCreatorList writes null, empty, and present entries with their exact framing.
//
// Example: a nil typed element emits 0; a nil value-list element emits VAL_NULL.
func WriteJavaCreatorList[T any, PT interface {
	*T
	Parcelable
}](
	ctx context.Context,
	p *Parcel,
	framing JavaListFraming,
	class string,
	values []PT,
) error {
	if err := framing.validate(); err != nil {
		return err
	}
	if len(values) > maxListCount {
		return fmt.Errorf("parcel: creator list count %d exceeds limit", len(values))
	}
	if p.parcelableDepth >= maxParcelableDepth {
		return fmt.Errorf("parcel: creator list nesting exceeds limit")
	}
	p.parcelableDepth++
	// Restore the nesting depth even when an item fails to encode.
	//
	// Example: a later list is not counted as a child of a failed list.
	defer func() { p.parcelableDepth-- }()
	p.writeCount(values == nil, len(values))
	for i, v := range values {
		var err error
		switch framing {
		case TypedCreatorList:
			p.WriteBool(v != nil)
			if v != nil {
				err = v.MarshalParcel(ctx, p)
			}
		case NamedCreatorList:
			err = WriteNamedCreator(ctx, p, class, v)
		case ValueCreatorList:
			if v == nil {
				err = p.WriteValue(ctx, NullValue{})
			} else {
				err = p.WriteValue(ctx, ParcelableValue{Class: class, Parcelable: v})
			}
		}
		if err != nil {
			return fmt.Errorf("parcel: creator list item %d: %w", i, err)
		}
	}
	return nil
}

// validate rejects framing values with no Java list wire contract.
//
// Example: an unknown framing cannot consume the null-list count.
func (f JavaListFraming) validate() error {
	switch f {
	case TypedCreatorList, NamedCreatorList, ValueCreatorList:
		return nil
	default:
		return fmt.Errorf("parcel: unknown creator list framing %d", f)
	}
}

// ReadJavaCreatorList decodes lists with exact item envelopes and bounded nesting.
//
// Example: a recursive typed list checks its count before allocating elements.
func ReadJavaCreatorList[T any, PT interface {
	*T
	Parcelable
}](
	p *Parcel,
	framing JavaListFraming,
	class string,
) (_ []PT, err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	if err := framing.validate(); err != nil {
		return nil, err
	}
	if p.parcelableDepth >= maxParcelableDepth {
		return nil, fmt.Errorf("parcel: creator list nesting exceeds limit")
	}
	p.parcelableDepth++
	// Restore the nesting depth even when the count or an item fails to decode.
	//
	// Example: a malformed list does not consume an unrelated list's depth budget.
	defer func() { p.parcelableDepth-- }()
	n, e := p.ReadInt32()
	if e != nil {
		return nil, e
	}
	if n == -1 {
		return nil, nil
	}
	if n < 0 || n > maxListCount || int(n) > (p.Len()-p.Position())/4 {
		return nil, fmt.Errorf("parcel: invalid creator list count %d", n)
	}
	values := make([]PT, n)
	for i := range values {
		v, err := readJavaCreatorItem[T, PT](p, framing, class)
		if err != nil {
			return nil, fmt.Errorf("parcel: creator list item %d: %w", i, err)
		}
		values[i] = v
	}
	scope.Commit()
	return values, nil
}

// readJavaCreatorItem decodes one item using its expected class and frame.
//
// Example: a value-framed object cannot read beyond its declared body length.
func readJavaCreatorItem[T any, PT interface {
	*T
	Parcelable
}](
	p *Parcel,
	framing JavaListFraming,
	class string,
) (PT, error) {
	switch framing {
	case TypedCreatorList:
		mark, err := p.ReadInt32()
		if err != nil || mark == 0 {
			return nil, err
		}
		if mark != 1 {
			return nil, fmt.Errorf("parcel: invalid typed presence %d", mark)
		}
		v := PT(new(T))
		if err := v.UnmarshalParcel(p); err != nil {
			return nil, err
		}
		return v, nil
	case NamedCreatorList:
		return ReadNamedCreator[T, PT](p, class)
	case ValueCreatorList:
		tag, err := p.ReadInt32()
		if err != nil || tag == ValNull {
			return nil, err
		}
		if tag != ValParcelable {
			return nil, fmt.Errorf("parcel: unexpected creator value tag %d: %w", tag, ErrIncompleteCodec)
		}
		length, err := p.ReadInt32()
		if err != nil {
			return nil, err
		}
		if length < 4 || int(length) > p.Len()-p.Position() {
			return nil, fmt.Errorf("parcel: invalid creator value length %d", length)
		}
		end := p.Position() + int(length)
		previous := p.ReadLimit()
		p.SetReadLimit(end)
		defer p.SetReadLimit(previous)
		v, err := ReadNamedCreator[T, PT](p, class)
		if err != nil {
			return nil, err
		}
		if v == nil || p.Position() != end {
			return nil, fmt.Errorf("parcel: invalid creator value body ending at %d, want %d", p.Position(), end)
		}
		return v, nil
	default:
		return nil, fmt.Errorf("parcel: unknown creator list framing %d", framing)
	}
}
