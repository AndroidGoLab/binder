package types

import (
	"bytes"
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

// Fixtures follow Uri.java: writeToParcel(out, null) writes NULL_TYPE_ID (0);
// StringUri.writeToParcel writes TYPE_ID (1) then writeString8(uriString).
func TestUriWire(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		uri  Uri
		wire func(*parcel.Parcel)
	}{
		{"null", Uri{}, func(p *parcel.Parcel) { p.WriteInt32(0) }},
		{"string", Uri{Value: "content://a/b?c=d"}, func(p *parcel.Parcel) {
			p.WriteInt32(1)
			p.WriteString("content://a/b?c=d")
		}},
	} {
		want := parcel.New()
		tc.wire(want)
		got := parcel.New()
		if err := tc.uri.MarshalParcel(ctx, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Data(), want.Data()) {
			t.Fatalf("%s: got %x want %x", tc.name, got.Data(), want.Data())
		}
		want.WriteInt32(42)
		want.SetPosition(0)
		var back Uri
		if err := back.UnmarshalParcel(want); err != nil || back != tc.uri {
			t.Fatalf("%s: decoded %#v, %v", tc.name, back, err)
		}
		if tail, _ := want.ReadInt32(); tail != 42 {
			t.Fatalf("%s: parcel not left after the uri", tc.name)
		}
	}
	// Opaque (2) and hierarchical (3) Uris also carry one String8.
	for _, id := range []int32{2, 3} {
		p := parcel.New()
		p.WriteInt32(id)
		p.WriteString("mailto:x@y")
		p.SetPosition(0)
		var u Uri
		if err := u.UnmarshalParcel(p); err != nil || u.Value != "mailto:x@y" {
			t.Fatalf("type %d: %#v, %v", id, u, err)
		}
	}
	p := parcel.New()
	p.WriteInt32(4)
	p.SetPosition(0)
	if err := new(Uri).UnmarshalParcel(p); err == nil {
		t.Fatal("unknown type id accepted")
	}
}
