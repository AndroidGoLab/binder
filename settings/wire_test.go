package settings

import (
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

func TestReadBundle(t *testing.T) {
	body := parcel.New()
	body.WriteInt32(3)
	body.WriteString16("value")
	body.WriteInt32(valString)
	body.WriteString16("600000")
	body.WriteString16("n")
	body.WriteInt32(valInteger)
	body.WriteInt32(7)
	body.WriteString16("z")
	body.WriteInt32(valNull)

	p := parcel.New()
	p.WriteInt32(int32(body.Len()))
	p.WriteInt32(bundleMagic)
	p.WriteRawBytes(body.Data())
	p.WriteInt32(42) // trailing data after the bundle
	p.SetPosition(0)

	got, err := ReadBundle(p)
	if err != nil {
		t.Fatal(err)
	}
	if got["value"] != "600000" || got["n"] != int32(7) || got["z"] != nil || len(got) != 3 {
		t.Fatalf("bundle = %#v", got)
	}
	if tail, err := p.ReadInt32(); err != nil || tail != 42 {
		t.Fatalf("tail = %d, %v", tail, err)
	}
}

func TestReadURI(t *testing.T) {
	p := parcel.New()
	writeURI(p, "content://settings/system/a")
	p.WriteInt32(uriHierarchical)
	p.WriteString("content")
	p.WriteInt32(partEncoded)
	p.WriteString("settings")
	p.WriteInt32(partBoth)
	p.WriteString("/system/b")
	p.WriteString("/system/b")
	p.WriteInt32(partDecoded)
	p.WriteNullString()
	p.WriteInt32(partDecoded)
	p.WriteNullString()
	p.SetPosition(0)

	if present, _ := p.ReadInt32(); present != 1 {
		t.Fatalf("present = %d", present)
	}
	for _, want := range []string{"content://settings/system/a", "content://settings/system/b"} {
		got, err := readURI(p)
		if err != nil || got != want {
			t.Fatalf("readURI = %q, %v; want %q", got, err, want)
		}
	}
}
