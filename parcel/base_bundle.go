package parcel

import (
	"context"
	"encoding/binary"
	"fmt"
)

const (
	// bundleMagic marks a Bundle body written by Java ('BNDL').
	bundleMagic = 0x4C444E42
	// bundleMagicNative marks a Bundle body written by native code ('BNDN').
	bundleMagicNative = 0x4C444E44
)

// BaseBundle is the shared body of android.os.Bundle and
// android.os.PersistableBundle as BaseBundle.writeToParcelInner writes it:
//
//	int32 length  (bytes after the magic; 0 = empty, then nothing else)
//	int32 magic   ('BNDL', or 'BNDN' when written by native code)
//	int32 count
//	count × { String16 key, Parcel.writeValue value }
//
// Entries keep wire order.
//
// Example: the extras of an Intent, or a VAL_BUNDLE value inside a list.
type BaseBundle struct {
	// Native records the 'BNDN' magic.
	Native  bool
	Entries []BundleEntry
}

// BundleEntry is one key/value pair of a BaseBundle.
//
// Example: {"value", StringValue("600000")} in a Settings reply.
type BundleEntry struct {
	Key   string
	Value Value
}

var _ Parcelable = (*BaseBundle)(nil)

// Get returns the value stored under key.
//
// Example: reply.Get("value") on a Settings provider reply.
func (b *BaseBundle) Get(key string) (Value, bool) {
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

// Put replaces the value stored under key, or appends the entry.
//
// Example: extras.Put("android.intent.extra.TEXT", StringValue("hi")).
func (b *BaseBundle) Put(
	key string,
	value Value,
) {
	for i := range b.Entries {
		if b.Entries[i].Key == key {
			b.Entries[i].Value = value
			return
		}
	}
	b.Entries = append(b.Entries, BundleEntry{Key: key, Value: value})
}

// MarshalParcel writes the bundle body as a non-null Bundle.
//
// Example: an AIDL method parameter of type Bundle.
func (b *BaseBundle) MarshalParcel(
	ctx context.Context,
	p *Parcel,
) error {
	return p.WriteBaseBundle(ctx, b)
}

// UnmarshalParcel reads a bundle body into b; a null (-1) body decodes as
// an empty bundle, since b itself cannot become nil.
//
// Example: an AIDL reply value of type Bundle.
func (b *BaseBundle) UnmarshalParcel(p *Parcel) error {
	read, err := p.ReadBaseBundle()
	if err != nil {
		return err
	}
	if read == nil {
		read = &BaseBundle{}
	}
	*b = *read
	return nil
}

// ReadBaseBundle reads a BaseBundle as Parcel.readBundle does: a length of
// -1 is a null bundle (nil).
//
// Example: read Intent extras.
func (p *Parcel) ReadBaseBundle() (_ *BaseBundle, err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	bundle, err := p.readBaseBundle(0)
	if err != nil {
		return nil, err
	}
	scope.Commit()
	return bundle, nil
}

// WriteBaseBundle writes b as Parcel.writeBundle does: nil is -1.
//
// Example: write Intent extras.
func (p *Parcel) WriteBaseBundle(
	ctx context.Context,
	b *BaseBundle,
) error {
	if b == nil {
		p.WriteInt32(-1)
		return nil
	}
	if len(b.Entries) == 0 {
		p.WriteInt32(0)
		return nil
	}
	lengthPos := p.Len()
	p.WriteInt32(-1)
	switch {
	case b.Native:
		p.WriteInt32(bundleMagicNative)
	default:
		p.WriteInt32(bundleMagic)
	}
	start := p.Len()
	p.WriteInt32(int32(len(b.Entries)))
	for _, e := range b.Entries {
		p.WriteString16(e.Key)
		if err := p.WriteValue(ctx, e.Value); err != nil {
			return fmt.Errorf("parcel: bundle key %q: %w", e.Key, err)
		}
	}
	binary.LittleEndian.PutUint32(p.Data()[lengthPos:], uint32(p.Len()-start))
	return nil
}

// readBaseBundle reads a BaseBundle whose values sit depth containers deep.
//
// Example: a Bundle nested in a list value.
func (p *Parcel) readBaseBundle(depth int) (*BaseBundle, error) {
	length, err := p.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("parcel: reading bundle length: %w", err)
	}
	switch {
	case length < 0:
		return nil, nil
	case length == 0:
		return &BaseBundle{}, nil
	}
	magic, err := p.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("parcel: reading bundle magic: %w", err)
	}
	b := &BaseBundle{}
	switch uint32(magic) {
	case bundleMagic:
	case bundleMagicNative:
		b.Native = true
	default:
		return nil, fmt.Errorf("parcel: bad bundle magic %#x", uint32(magic))
	}
	start := p.Position()
	if int(length) > p.Len()-start {
		return nil, fmt.Errorf("parcel: bundle length %d exceeds the %d remaining bytes", length, p.Len()-start)
	}
	end := start + int(length)
	previous := p.ReadLimit()
	p.SetReadLimit(end)
	defer p.SetReadLimit(previous)
	count, err := p.readArrayCount(8)
	if err != nil {
		return nil, fmt.Errorf("parcel: bundle: %w", err)
	}
	if count < 0 {
		return nil, fmt.Errorf("parcel: bundle with a null entry count")
	}
	b.Entries = make([]BundleEntry, count)
	for i := range b.Entries {
		e := &b.Entries[i]
		if e.Key, err = p.ReadString16(); err != nil {
			return nil, fmt.Errorf("parcel: bundle entry %d key: %w", i, err)
		}
		if e.Value, err = p.readValue(depth + 1); err != nil {
			return nil, fmt.Errorf("parcel: bundle key %q: %w", e.Key, err)
		}
	}
	if p.Position() != end {
		return nil, fmt.Errorf("parcel: bundle entries used %d bytes, length says %d", p.Position()-start, length)
	}
	return b, nil
}
