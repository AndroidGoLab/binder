package parcel

import "fmt"

// TypedMapEntryReader defines the wire key and value codecs for a typed map.
//
// Example: a generated adapter reads an int key and a typed descriptor value.
type TypedMapEntryReader[K comparable, V any] interface {
	// ReadKey advances over one map key.
	//
	// Example: read an integer that selects which entry owns the decoded value.
	ReadKey(*Parcel) (K, error)
	// ReadValue advances over one map value.
	//
	// Example: provisionally claim a descriptor until its map entry is retained.
	ReadValue(*Parcel) (V, error)
}

// ReadTypedMapEntries reads fresh map storage and settles displaced entries inside the active custody graph. A negative count represents a null map.
//
// Example: a repeated key releases its displaced descriptor unless the replacement aliases it.
func ReadTypedMapEntries[K comparable, V any](
	p *Parcel,
	count int,
	codec TypedMapEntryReader[K, V],
) (_ map[K]V, err error) {
	if count < 0 {
		return nil, nil
	}
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	values := make(map[K]V, count)
	var holds map[K]*fdDecodeHold
	for i := range count {
		mark := p.markFDDecode()
		key, err := codec.ReadKey(p)
		if err != nil {
			return nil, fmt.Errorf("parcel: map key %d: %w", i, err)
		}
		value, err := codec.ReadValue(p)
		if err != nil {
			return nil, fmt.Errorf("parcel: map value %d: %w", i, err)
		}
		hold := p.groupFDDecode(mark)
		previous := holds[key]
		if hold != nil {
			if holds == nil {
				holds = make(map[K]*fdDecodeHold)
			}
			holds[key] = hold
		} else {
			delete(holds, key)
		}
		if err := previous.release(); err != nil {
			return nil, fmt.Errorf("parcel: release displaced map entry %d: %w", i, err)
		}
		values[key] = value
	}
	scope.Commit()
	return values, nil
}

// InlineChildReplacement reads into a staged embedded field without disposing its caller-owned preimage.
//
// Example: a self-owning child installs a newly decoded capture without closing an aliased old fence.
type InlineChildReplacement interface {
	// UnmarshalParcelReplacement installs the staged result without closing the passed preimage.
	//
	// Example: replace a capture field while the caller still owns its old fence.
	UnmarshalParcelReplacement(*Parcel) error
}

// ReadTypedInlineChild reads an embedded staged child while retaining ordinary codec omission behavior.
//
// Example: decode a field of a sized Parcelable while leaving the caller's preimage live.
func ReadTypedInlineChild(
	p *Parcel,
	destination Parcelable,
) error {
	if replacement, ok := destination.(InlineChildReplacement); ok {
		return replacement.UnmarshalParcelReplacement(p)
	}
	return destination.UnmarshalParcel(p)
}
