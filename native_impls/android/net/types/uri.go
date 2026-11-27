package types

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// Uri is android.net.Uri, a Java parcelable written by Uri.writeToParcel
// (Uri.java, android16-release):
//
//	int32 typeId   (0 = null, 1 = StringUri, 2 = OpaqueUri, 3 = HierarchicalUri)
//	String8 uri    (only for a non-null Uri; all three kinds write toString())
//
// The zero value is the null Uri. A non-empty Value is sent as a StringUri,
// which the receiver parses lazily, like Uri.parse.
type Uri struct {
	Value string
}

const (
	uriTypeNull         = 0
	uriTypeString       = 1
	uriTypeHierarchical = 3
)

var _ parcel.Parcelable = (*Uri)(nil)

// String returns the URI text; "" for the null Uri.
func (u Uri) String() string { return u.Value }

// MarshalParcel writes the Uri as Uri.writeToParcel(out, uri) does.
func (u *Uri) MarshalParcel(
	_ context.Context,
	p *parcel.Parcel,
) error {
	if u.Value == "" {
		p.WriteInt32(uriTypeNull)
		return nil
	}
	p.WriteInt32(uriTypeString)
	p.WriteString(u.Value)
	return nil
}

// UnmarshalParcel reads a Uri as Uri.CREATOR.createFromParcel does.
func (u *Uri) UnmarshalParcel(
	p *parcel.Parcel,
) error {
	*u = Uri{}
	typeID, err := p.ReadInt32()
	if err != nil {
		return err
	}
	switch {
	case typeID == uriTypeNull:
		return nil
	case typeID >= uriTypeString && typeID <= uriTypeHierarchical:
		u.Value, err = p.ReadString()
		return err
	default:
		return fmt.Errorf("uri: unknown type id %d", typeID)
	}
}
