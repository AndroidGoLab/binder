package parcel

import (
	"context"
	"fmt"
)

// UUID128 stores the two signed Java UUID words in wire order.
//
// Example: StorageUuid retains most-significant bits before least-significant bits.
type UUID128 struct{ Most, Least int64 }

// WriteNullableUUID128 writes an explicit flag and, if present, both words.
//
// Example: a nil storage UUID writes only the zero flag.
func (p *Parcel) WriteNullableUUID128(v *UUID128) {
	p.WriteBool(v != nil)
	if v != nil {
		p.WriteInt64(v.Most)
		p.WriteInt64(v.Least)
	}
}

// ReadNullableUUID128 reads the storage UUID envelope without consuming its follower.
//
// Example: an absent storage UUID leaves the following source directory untouched.
func (p *Parcel) ReadNullableUUID128() (*UUID128, error) {
	n, err := p.ReadInt32()
	if err != nil || n == 0 {
		return nil, err
	}
	if n != 1 {
		return nil, fmt.Errorf("parcel: invalid UUID presence %d", n)
	}
	a, err := p.ReadInt64()
	if err != nil {
		return nil, err
	}
	b, err := p.ReadInt64()
	if err != nil {
		return nil, err
	}
	return &UUID128{a, b}, nil
}

// SparseInt32ArrayEntry stores one sparse key and its Java value-enveloped array.
//
// Example: a nil Value writes VAL_NULL, not an empty integer array.
type SparseInt32ArrayEntry struct {
	Key   int32
	Value []int32
}

// WriteSparseInt32Arrays emits a nullable sparse body without an outer value tag.
//
// Example: splitDependencies writes its count before keyed value envelopes.
func (p *Parcel) WriteSparseInt32Arrays(
	ctx context.Context,
	entries []SparseInt32ArrayEntry,
) error {
	p.writeCount(entries == nil, len(entries))
	for _, e := range entries {
		p.WriteInt32(e.Key)
		var v Value = NullValue{}
		if e.Value != nil {
			v = IntArrayValue(e.Value)
		}
		if err := p.WriteValue(ctx, v); err != nil {
			return err
		}
	}
	return nil
}

// ReadSparseInt32Arrays accepts only null and int-array values inside the sparse body.
//
// Example: a nested String is not treated as an integer-array dependency.
func (p *Parcel) ReadSparseInt32Arrays() ([]SparseInt32ArrayEntry, error) {
	n, err := p.readArrayCount(8)
	if err != nil || n < 0 {
		return nil, err
	}
	out := make([]SparseInt32ArrayEntry, n)
	for i := range out {
		k, err := p.ReadInt32()
		if err != nil {
			return nil, err
		}
		out[i].Key = k
		tag, err := p.ReadInt32()
		if err != nil {
			return nil, err
		}
		switch tag {
		case ValNull:
		case ValIntArray:
			out[i].Value, err = p.readArrayWords()
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("parcel: sparse integer array %d has value tag %d", k, tag)
		}
	}
	return out, nil
}

// WriteParcelledBoolean writes the three distinct ForBoolean states.
//
// Example: true is -1 while absent is 1.
func (p *Parcel) WriteParcelledBoolean(v *bool) {
	switch {
	case v == nil:
		p.WriteInt32(1)
	case *v:
		p.WriteInt32(-1)
	default:
		p.WriteInt32(0)
	}
}

// ReadParcelledBoolean reads a ForBoolean word and rejects invalid states.
//
// Example: zero returns a present false, not null.
func (p *Parcel) ReadParcelledBoolean() (*bool, error) {
	n, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	switch n {
	case 1:
		return nil, nil
	case 0, -1:
		v := n == -1
		return &v, nil
	default:
		return nil, fmt.Errorf("parcel: invalid parcelled Boolean %d", n)
	}
}

// String16Entry stores a nullable Java string map entry in wire order.
//
// Example: process-to-class entries retain their original ordering.
type String16Entry struct{ Key, Value *string }

// WriteString16Entries emits counted Java string pairs; an absent map writes zero.
//
// Example: ApplicationInfo writes each process name followed by its class name.
func (p *Parcel) WriteString16Entries(entries []String16Entry) {
	p.WriteInt32(int32(len(entries)))
	for _, e := range entries {
		p.WriteNullableString16(e.Key)
		p.WriteNullableString16(e.Value)
	}
}

// ReadString16Entries reads counted Java string pairs, preserving order.
//
// Example: a zero count leaves the next configuration field unread.
func (p *Parcel) ReadString16Entries() ([]String16Entry, error) {
	n, err := p.readArrayCount(8)
	if err != nil {
		return nil, err
	}
	if n < 0 {
		return nil, fmt.Errorf("parcel: invalid string pair count %d", n)
	}
	if n == 0 {
		return nil, nil
	}
	out := make([]String16Entry, n)
	for i := range out {
		out[i].Key, err = p.ReadNullableString16()
		if err != nil {
			return nil, err
		}
		out[i].Value, err = p.ReadNullableString16()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
