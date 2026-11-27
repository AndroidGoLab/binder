package types

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// Bundle is android.os.Bundle, a Java parcelable whose wire format is
// defined by BaseBundle.writeToParcelInner and Parcel.writeValue:
//
//	int32  length   (bytes after the magic; 0 = empty, then no magic)
//	int32  magic    ('BNDL', or 'BNDN' for bundles written by native code)
//	int32  count
//	count × { String16 key, int32 valueType, value }
//
// String, Integer, Long, Boolean, String[], List, null and nested Bundle values are decoded.
// Decoding stops at the first value of another type; that entry and every
// entry after it are kept as raw bytes and re-emitted unchanged by
// MarshalParcel, so no data is dropped.
type Bundle struct {
	// Native records the 'BNDN' magic.
	Native bool
	// Entries holds the decoded entries in wire order. Values are nil,
	// string, int32, int64, bool, []string (nil for a null array),
	// BundleList or *Bundle.
	Entries []BundleEntry
	// Raw holds the undecoded tail entries, starting at the first entry
	// whose value type is not decoded.
	Raw []byte
	// RawCount is the number of entries in Raw.
	RawCount int32
	// rawHasObjects reports whether Raw spans binder or file-descriptor
	// objects, which cannot be re-emitted as bytes.
	rawHasObjects bool
}

// BundleEntry is one key/value pair of a Bundle.
type BundleEntry struct {
	Key   string
	Value any
}

// BundleList is a java.util.List value (Parcel.writeList), e.g. the
// ArrayList<String> from Bundle.putStringArrayList. Elements have the
// Bundle value types; nil is a null list.
type BundleList []any

const (
	bundleMagic       = 0x4C444E42 // 'BNDL'
	bundleMagicNative = 0x4C444E44 // 'BNDN'
	maxBundleEntries  = 1 << 16
	maxBundleDepth    = 32
)

var _ parcel.Parcelable = (*Bundle)(nil)

// Get returns the value stored under key among the decoded entries.
func (b *Bundle) Get(key string) (any, bool) {
	if b == nil {
		return nil, false
	}
	for _, e := range b.Entries {
		if e.Key == key {
			return e.Value, true
		}
	}
	return nil, false
}

// ErrUndecodedEntries reports a change to a Bundle whose undecoded tail
// (Raw) may already hold the key: the tail cannot be searched, so writing
// the entry could emit the key twice.
var ErrUndecodedEntries = errors.New("bundle: has undecoded entries; cannot safely set a key")

// Put replaces the decoded entry for key or appends one. It fails with
// ErrUndecodedEntries when the Bundle carries undecoded entries.
func (b *Bundle) Put(key string, value any) error {
	for i := range b.Entries {
		if b.Entries[i].Key == key {
			b.Entries[i].Value = value
			return nil
		}
	}
	if b.RawCount > 0 {
		return ErrUndecodedEntries
	}
	b.Entries = append(b.Entries, BundleEntry{Key: key, Value: value})
	return nil
}

// ReadBundle reads a Bundle as Parcel.readBundle does: a length of -1 is null.
func ReadBundle(p *parcel.Parcel) (*Bundle, error) {
	return readBundle(p, 0)
}

// WriteBundle writes a Bundle as Parcel.writeBundle does: nil is -1.
func WriteBundle(ctx context.Context, p *parcel.Parcel, b *Bundle) error {
	if b == nil {
		p.WriteInt32(-1)
		return nil
	}
	return b.MarshalParcel(ctx, p)
}

// MarshalParcel writes the Bundle body (never null).
func (b *Bundle) MarshalParcel(
	ctx context.Context,
	p *parcel.Parcel,
) error {
	if b.rawHasObjects {
		return fmt.Errorf("bundle: undecoded entries carry binder objects and cannot be re-emitted")
	}
	count := len(b.Entries) + int(b.RawCount)
	if count == 0 {
		p.WriteInt32(0)
		return nil
	}
	lengthPos := p.Len()
	p.WriteInt32(-1)
	if b.Native {
		p.WriteInt32(bundleMagicNative)
	} else {
		p.WriteInt32(bundleMagic)
	}
	start := p.Len()
	p.WriteInt32(int32(count))
	for _, e := range b.Entries {
		p.WriteString16(e.Key)
		if err := writeBundleValue(ctx, p, e.Value); err != nil {
			return fmt.Errorf("bundle key %q: %w", e.Key, err)
		}
	}
	p.WriteRawBytes(b.Raw)
	binary.LittleEndian.PutUint32(p.Data()[lengthPos:], uint32(p.Len()-start))
	return nil
}

// UnmarshalParcel reads the Bundle body; a null (-1) body decodes as empty.
func (b *Bundle) UnmarshalParcel(
	p *parcel.Parcel,
) error {
	return b.unmarshal(p, 0)
}

func readBundle(p *parcel.Parcel, depth int) (*Bundle, error) {
	pos := p.Position()
	length, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if length < 0 {
		return nil, nil
	}
	p.SetPosition(pos)
	b := &Bundle{}
	if err := b.unmarshal(p, depth); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Bundle) unmarshal(p *parcel.Parcel, depth int) error {
	if depth > maxBundleDepth {
		return fmt.Errorf("bundle nesting deeper than %d", maxBundleDepth)
	}
	*b = Bundle{}
	length, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if length <= 0 {
		return nil
	}
	magic, err := p.ReadInt32()
	if err != nil {
		return err
	}
	switch uint32(magic) {
	case bundleMagic:
	case bundleMagicNative:
		b.Native = true
	default:
		return fmt.Errorf("bad bundle magic %#x", uint32(magic))
	}
	start := p.Position()
	end := start + int(length)
	if end > p.Len() {
		return fmt.Errorf("bundle length %d exceeds parcel", length)
	}
	count, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if count < 0 || count > maxBundleEntries {
		return fmt.Errorf("bad bundle entry count %d", count)
	}
	for i := int32(0); i < count; i++ {
		entryPos := p.Position()
		key, err := p.ReadString16()
		if err != nil {
			return err
		}
		value, ok, err := readBundleValue(p, depth)
		if err != nil {
			return fmt.Errorf("bundle key %q: %w", key, err)
		}
		if !ok {
			b.Raw = append([]byte(nil), p.Data()[entryPos:end]...)
			b.RawCount = count - i
			for _, off := range p.Objects() {
				if off >= uint64(entryPos) && off < uint64(end) {
					b.rawHasObjects = true
				}
			}
			break
		}
		b.Entries = append(b.Entries, BundleEntry{Key: key, Value: value})
	}
	if p.Position() > end {
		return fmt.Errorf("bundle entries overrun the declared length by %d bytes", p.Position()-end)
	}
	p.SetPosition(end)
	return nil
}

// readBundleValue reads one Parcel.writeValue payload; ok is false for an
// undecoded value type.
func readBundleValue(p *parcel.Parcel, depth int) (_ any, ok bool, _ error) {
	typ, err := p.ReadInt32()
	if err != nil {
		return nil, false, err
	}
	switch typ {
	case parcel.ValNull:
		return nil, true, nil
	case parcel.ValString:
		s, err := p.ReadNullableString16()
		if err != nil || s == nil {
			return nil, err == nil, err
		}
		return *s, true, nil
	case parcel.ValInteger:
		v, err := p.ReadInt32()
		return v, err == nil, err
	case parcel.ValLong:
		v, err := p.ReadInt64()
		return v, err == nil, err
	case parcel.ValBoolean:
		v, err := p.ReadInt32()
		return v != 0, err == nil, err
	case parcel.ValBundle:
		v, err := readBundle(p, depth+1)
		return v, err == nil, err
	case parcel.ValStringArray:
		v, err := readStringArray(p)
		return v, err == nil, err
	case parcel.ValList:
		return readList(p, depth)
	default:
		return nil, false, nil
	}
}

// readList reads Parcel.writeValue(List) after its type tag: the byte
// length of the rest (writeValue's length prefix, Android 13+), then
// Parcel.writeList's int32 count (-1 for null) and that many values. ok is
// false when an element has an undecoded type.
func readList(p *parcel.Parcel, depth int) (_ BundleList, ok bool, _ error) {
	length, err := p.ReadInt32()
	if err != nil {
		return nil, false, err
	}
	if length < 4 || int(length) > p.Len()-p.Position() {
		return nil, false, fmt.Errorf("bad list length %d", length)
	}
	start := p.Position()
	end := start + int(length)
	n, err := p.ReadInt32()
	if err != nil {
		return nil, false, err
	}
	var list BundleList
	switch {
	case n < 0:
	case n > maxBundleEntries || int(n)*4 > end-p.Position():
		return nil, false, fmt.Errorf("bad list count %d", n)
	default:
		list = make(BundleList, n)
		for i := range list {
			v, ok, err := readBundleValue(p, depth)
			if err != nil || !ok {
				return nil, false, err
			}
			list[i] = v
		}
	}
	if p.Position() != end {
		return nil, false, fmt.Errorf("list length %d disagrees with its %d-byte contents", length, p.Position()-start)
	}
	return list, true, nil
}

// writeList writes v as readList reads it.
func writeList(ctx context.Context, p *parcel.Parcel, v BundleList) error {
	lengthPos := p.Len()
	p.WriteInt32(-1)
	start := p.Len()
	if v == nil {
		p.WriteInt32(-1)
	} else {
		p.WriteInt32(int32(len(v)))
	}
	for i, e := range v {
		if err := writeBundleValue(ctx, p, e); err != nil {
			return fmt.Errorf("list element %d: %w", i, err)
		}
	}
	binary.LittleEndian.PutUint32(p.Data()[lengthPos:], uint32(p.Len()-start))
	return nil
}

func writeBundleValue(ctx context.Context, p *parcel.Parcel, value any) error {
	switch v := value.(type) {
	case nil:
		p.WriteInt32(parcel.ValNull)
	case string:
		p.WriteInt32(parcel.ValString)
		p.WriteString16(v)
	case int32:
		p.WriteInt32(parcel.ValInteger)
		p.WriteInt32(v)
	case int64:
		p.WriteInt32(parcel.ValLong)
		p.WriteInt64(v)
	case bool:
		p.WriteInt32(parcel.ValBoolean)
		if v {
			p.WriteInt32(1)
		} else {
			p.WriteInt32(0)
		}
	case *Bundle:
		p.WriteInt32(parcel.ValBundle)
		return WriteBundle(ctx, p, v)
	case []string:
		p.WriteInt32(parcel.ValStringArray)
		p.WriteStringList(v)
	case BundleList:
		p.WriteInt32(parcel.ValList)
		return writeList(ctx, p, v)
	default:
		return fmt.Errorf("unsupported bundle value type %T", value)
	}
	return nil
}

// readStringArray reads Parcel.writeStringArray: an int32 count (-1 for
// null, decoded as a nil slice) then that many nullable String16 values; a
// null element decodes as "".
func readStringArray(p *parcel.Parcel) ([]string, error) {
	n, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if n < 0 {
		return nil, nil
	}
	if n > maxBundleEntries || int(n)*4 > p.Len()-p.Position() {
		return nil, fmt.Errorf("bad string array length %d", n)
	}
	out := make([]string, n)
	for i := range out {
		s, err := p.ReadNullableString16()
		if err != nil {
			return nil, err
		}
		if s != nil {
			out[i] = *s
		}
	}
	return out, nil
}
