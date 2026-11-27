package types

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// AppOpsManagerPackageOps is android.app.AppOpsManager.PackageOps, a Java
// parcelable without a size header (AppOpsManager.java):
//
//	PackageOps: String packageName, int uid, int count, count × OpEntry
//	OpEntry:    int op, int mode, Map<String, AttributedOpEntry> (writeMap)
//
// writeMap writes int N (-1 for null), then N × {writeValue(key),
// writeValue(value)}. Keys are VAL_STRING. Values are parcelables written
// length-prefixed (VAL_PARCELABLE, int length, class name, body), so each
// attributed entry is kept as raw bytes without decoding its layout.
type AppOpsManagerPackageOps struct {
	PackageName string
	Uid         int32
	Entries     []AppOpsManagerPackageOpsEntry
}

// AppOpsManagerPackageOpsEntry is one AppOpsManager.OpEntry of a PackageOps.
// The generated AppOpsManagerOpEntry has no codec, so this type carries it.
type AppOpsManagerPackageOpsEntry struct {
	Op   int32
	Mode int32
	// AttributedOpEntries maps attribution tags to the raw, length-prefixed
	// writeValue payload of each AttributedOpEntry; nil for a null map.
	AttributedOpEntries map[string][]byte
}

const (
	appOpsValString     = 0
	appOpsValNull       = -1
	appOpsMaxEntries    = 1 << 16
	appOpsValParcelable = 4
)

var _ parcel.Parcelable = (*AppOpsManagerPackageOps)(nil)

// MarshalParcel writes the PackageOps body as Java's writeToParcel does.
func (s *AppOpsManagerPackageOps) MarshalParcel(
	ctx context.Context,
	p *parcel.Parcel,
) error {
	p.WriteString16(s.PackageName)
	p.WriteInt32(s.Uid)
	p.WriteInt32(int32(len(s.Entries)))
	for _, e := range s.Entries {
		p.WriteInt32(e.Op)
		p.WriteInt32(e.Mode)
		if e.AttributedOpEntries == nil {
			p.WriteInt32(-1)
			continue
		}
		p.WriteInt32(int32(len(e.AttributedOpEntries)))
		for tag, raw := range e.AttributedOpEntries {
			p.WriteInt32(appOpsValString)
			p.WriteString16(tag)
			p.WriteRawBytes(raw)
		}
	}
	return nil
}

// UnmarshalParcel reads the PackageOps body as Java's createFromParcel does.
func (s *AppOpsManagerPackageOps) UnmarshalParcel(
	p *parcel.Parcel,
) error {
	var err error
	if s.PackageName, err = p.ReadString16(); err != nil {
		return err
	}
	if s.Uid, err = p.ReadInt32(); err != nil {
		return err
	}
	n, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if n < 0 || n > appOpsMaxEntries {
		return fmt.Errorf("PackageOps %q: bad entry count %d", s.PackageName, n)
	}
	s.Entries = make([]AppOpsManagerPackageOpsEntry, n)
	for i := range s.Entries {
		if err := s.Entries[i].unmarshal(p); err != nil {
			return fmt.Errorf("PackageOps %q entry %d: %w", s.PackageName, i, err)
		}
	}
	return nil
}

func (e *AppOpsManagerPackageOpsEntry) unmarshal(p *parcel.Parcel) error {
	var err error
	if e.Op, err = p.ReadInt32(); err != nil {
		return err
	}
	if e.Mode, err = p.ReadInt32(); err != nil {
		return err
	}
	n, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if n < 0 {
		e.AttributedOpEntries = nil
		return nil
	}
	if n > appOpsMaxEntries {
		return fmt.Errorf("bad attributed entry count %d", n)
	}
	e.AttributedOpEntries = make(map[string][]byte, n)
	for i := int32(0); i < n; i++ {
		keyType, err := p.ReadInt32()
		if err != nil {
			return err
		}
		var tag string
		switch keyType {
		case appOpsValString:
			s, err := p.ReadNullableString16()
			if err != nil {
				return err
			}
			if s != nil {
				tag = *s
			}
		case appOpsValNull:
		default:
			return fmt.Errorf("attributed entry key: value type %d, want String", keyType)
		}
		raw, err := readLengthPrefixedValue(p)
		if err != nil {
			return fmt.Errorf("attributed entry %q: %w", tag, err)
		}
		e.AttributedOpEntries[tag] = raw
	}
	return nil
}

// readLengthPrefixedValue returns the raw bytes of one writeValue payload
// whose type is length-prefixed (VAL_PARCELABLE and the other types for
// which Parcel.isLengthPrefixed is true): int type, int length, length bytes.
func readLengthPrefixedValue(p *parcel.Parcel) ([]byte, error) {
	start := p.Position()
	typ, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if typ == appOpsValNull {
		return append([]byte(nil), p.Data()[start:p.Position()]...), nil
	}
	if typ != appOpsValParcelable {
		return nil, fmt.Errorf("value type %d, want Parcelable", typ)
	}
	length, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	end := p.Position() + int(length)
	if length < 0 || end > p.Len() {
		return nil, fmt.Errorf("bad parcelable value length %d", length)
	}
	p.SetPosition(end)
	return append([]byte(nil), p.Data()[start:end]...), nil
}
