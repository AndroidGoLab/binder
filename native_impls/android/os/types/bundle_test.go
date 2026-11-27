package types

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

// javaBundle builds a Bundle as BaseBundle.writeToParcelInner writes it.
func javaBundle(magic int32, count int32, entries func(*parcel.Parcel)) []byte {
	body := parcel.New()
	body.WriteInt32(count)
	entries(body)
	p := parcel.New()
	p.WriteInt32(int32(body.Len()))
	p.WriteInt32(magic)
	p.WriteRawBytes(body.Data())
	return p.Data()
}

func readFixture(t *testing.T, wire []byte) (*Bundle, *parcel.Parcel) {
	t.Helper()
	p := parcel.New()
	p.WriteRawBytes(wire)
	p.WriteInt32(42) // data after the bundle
	p.SetPosition(0)
	b, err := ReadBundle(p)
	if err != nil {
		t.Fatalf("ReadBundle: %v", err)
	}
	if tail, err := p.ReadInt32(); err != nil || tail != 42 {
		t.Fatalf("parcel not left at bundle end: tail = %d, %v", tail, err)
	}
	return b, p
}

func marshal(t *testing.T, b *Bundle) []byte {
	t.Helper()
	p := parcel.New()
	if err := WriteBundle(context.Background(), p, b); err != nil {
		t.Fatalf("WriteBundle: %v", err)
	}
	return p.Data()
}

func TestBundleNull(t *testing.T) {
	p := parcel.New()
	p.WriteInt32(-1)
	b, _ := readFixture(t, p.Data())
	if b != nil {
		t.Fatalf("null bundle = %#v", b)
	}
	if got := marshal(t, nil); !bytes.Equal(got, p.Data()) {
		t.Fatalf("null marshal = %x, want %x", got, p.Data())
	}
}

func TestBundleEmpty(t *testing.T) {
	p := parcel.New()
	p.WriteInt32(0) // empty: length 0 and no magic
	b, _ := readFixture(t, p.Data())
	if b == nil || len(b.Entries) != 0 || b.RawCount != 0 {
		t.Fatalf("empty bundle = %#v", b)
	}
	if got := marshal(t, b); !bytes.Equal(got, p.Data()) {
		t.Fatalf("empty marshal = %x, want %x", got, p.Data())
	}
}

func TestBundleValueTypesRoundTrip(t *testing.T) {
	nested := javaBundle(bundleMagic, 1, func(p *parcel.Parcel) {
		p.WriteString16("inner")
		p.WriteInt32(parcel.ValInteger)
		p.WriteInt32(5)
	})
	for _, tc := range []struct {
		name  string
		magic int32
	}{
		{"BNDL", bundleMagic},
		{"BNDN", bundleMagicNative},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := javaBundle(tc.magic, 7, func(p *parcel.Parcel) {
				p.WriteString16("value")
				p.WriteInt32(parcel.ValString)
				p.WriteString16("600000")
				p.WriteString16("i")
				p.WriteInt32(parcel.ValInteger)
				p.WriteInt32(-7)
				p.WriteString16("l")
				p.WriteInt32(parcel.ValLong)
				p.WriteInt64(1 << 40)
				p.WriteString16("t")
				p.WriteInt32(parcel.ValBoolean)
				p.WriteInt32(1)
				p.WriteString16("f")
				p.WriteInt32(parcel.ValBoolean)
				p.WriteInt32(0)
				p.WriteString16("z")
				p.WriteInt32(parcel.ValNull)
				p.WriteString16("b")
				p.WriteInt32(parcel.ValBundle)
				p.WriteRawBytes(nested)
			})
			b, _ := readFixture(t, wire)
			if b.Native != (tc.magic == bundleMagicNative) {
				t.Fatalf("Native = %v", b.Native)
			}
			want := map[string]any{"value": "600000", "i": int32(-7), "l": int64(1 << 40), "t": true, "f": false, "z": nil}
			for k, w := range want {
				if got, ok := b.Get(k); !ok || got != w {
					t.Errorf("%s = %#v (%v), want %#v", k, got, ok, w)
				}
			}
			inner, _ := b.Get("b")
			if v, _ := inner.(*Bundle).Get("inner"); v != int32(5) {
				t.Errorf("nested inner = %#v", v)
			}
			if got := marshal(t, b); !bytes.Equal(got, wire) {
				t.Fatalf("round trip:\n got %x\nwant %x", got, wire)
			}
		})
	}
}

func TestBundleUnknownTypeKeepsRaw(t *testing.T) {
	const valParcelable = 4
	wire := javaBundle(bundleMagic, 3, func(p *parcel.Parcel) {
		p.WriteString16("known")
		p.WriteInt32(parcel.ValInteger)
		p.WriteInt32(1)
		p.WriteString16("parcelable")
		p.WriteInt32(valParcelable)
		p.WriteInt32(8) // length prefix
		p.WriteInt32(0x11111111)
		p.WriteInt32(0x22222222)
		p.WriteString16("after")
		p.WriteInt32(parcel.ValString)
		p.WriteString16("x")
	})
	b, _ := readFixture(t, wire)
	if len(b.Entries) != 1 || b.RawCount != 2 || len(b.Raw) == 0 {
		t.Fatalf("bundle = %#v", b)
	}
	if got := marshal(t, b); !bytes.Equal(got, wire) {
		t.Fatalf("raw entries not re-emitted:\n got %x\nwant %x", got, wire)
	}
	// The undecoded tail may hold any key, so setting a new key must fail
	// rather than risk a duplicate; a decoded key can still be replaced.
	if err := b.Put("after", "y"); !errors.Is(err, ErrUndecodedEntries) {
		t.Fatalf("Put over undecoded tail = %v", err)
	}
	if err := b.Put("known", int32(2)); err != nil {
		t.Fatalf("Put decoded key = %v", err)
	}
}

func TestBundleOverrunIsError(t *testing.T) {
	// Declared length covers the count only, but one entry follows it.
	p := parcel.New()
	p.WriteInt32(4)
	p.WriteInt32(bundleMagic)
	p.WriteInt32(1)
	p.WriteString16("k")
	p.WriteInt32(parcel.ValInteger)
	p.WriteInt32(1)
	p.SetPosition(0)
	if _, err := ReadBundle(p); err == nil {
		t.Fatal("overrunning bundle accepted")
	}
}

func TestBundleBuildAndRead(t *testing.T) {
	b := &Bundle{}
	for _, kv := range []BundleEntry{{"k", "v"}, {"k", "w"}, {"n", int64(3)}} {
		if err := b.Put(kv.Key, kv.Value); err != nil {
			t.Fatal(err)
		}
	}
	p := parcel.New()
	if err := WriteBundle(context.Background(), p, b); err != nil {
		t.Fatal(err)
	}
	p.SetPosition(0)
	got, err := ReadBundle(p)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := got.Get("k"); v != "w" || len(got.Entries) != 2 {
		t.Fatalf("bundle = %#v", got)
	}
}

// String[] is VAL_STRINGARRAY (14) followed by Parcel.writeStringArray.
func TestBundleStringArray(t *testing.T) {
	wire := javaBundle(bundleMagic, 3, func(p *parcel.Parcel) {
		p.WriteString16("args")
		p.WriteInt32(parcel.ValStringArray)
		p.WriteInt32(2)
		p.WriteString16("-l")
		p.WriteString16("ünï")
		p.WriteString16("empty")
		p.WriteInt32(parcel.ValStringArray)
		p.WriteInt32(0)
		p.WriteString16("null")
		p.WriteInt32(parcel.ValStringArray)
		p.WriteInt32(-1)
	})
	b, _ := readFixture(t, wire)
	args, _ := b.Get("args")
	if got, ok := args.([]string); !ok || len(got) != 2 || got[0] != "-l" || got[1] != "ünï" {
		t.Fatalf("args = %#v", args)
	}
	if v, _ := b.Get("empty"); v == nil || len(v.([]string)) != 0 || v.([]string) == nil {
		t.Fatalf("empty = %#v", v)
	}
	if v, ok := b.Get("null"); !ok || v.([]string) != nil {
		t.Fatalf("null = %#v", v)
	}
	if got := marshal(t, b); !bytes.Equal(got, wire) {
		t.Fatalf("round trip:\n got %x\nwant %x", got, wire)
	}
	// A null element decodes as "".
	nullElem := javaBundle(bundleMagic, 1, func(p *parcel.Parcel) {
		p.WriteString16("a")
		p.WriteInt32(parcel.ValStringArray)
		p.WriteInt32(1)
		p.WriteInt32(-1)
	})
	b, _ = readFixture(t, nullElem)
	if v, _ := b.Get("a"); len(v.([]string)) != 1 || v.([]string)[0] != "" {
		t.Fatalf("null element = %#v", v)
	}
	// A count larger than the remaining bytes is an error, not an allocation.
	bad := javaBundle(bundleMagic, 1, func(p *parcel.Parcel) {
		p.WriteString16("a")
		p.WriteInt32(parcel.ValStringArray)
		p.WriteInt32(1000)
	})
	p := parcel.New()
	p.WriteRawBytes(bad)
	p.SetPosition(0)
	if _, err := ReadBundle(p); err == nil {
		t.Fatal("oversized string array accepted")
	}
}

// javaList writes Parcel.writeValue(List): VAL_LIST, the byte length of the
// rest (Android 13+ length prefix), then Parcel.writeList's count and values.
func javaList(p *parcel.Parcel, count int32, values func(*parcel.Parcel)) {
	body := parcel.New()
	body.WriteInt32(count)
	values(body)
	p.WriteInt32(parcel.ValList)
	p.WriteInt32(int32(body.Len()))
	p.WriteRawBytes(body.Data())
}

func TestBundleList(t *testing.T) {
	// SettingsProvider's LIST_<table> reply: putStringArrayList.
	wire := javaBundle(bundleMagic, 2, func(p *parcel.Parcel) {
		p.WriteString16("result_settings_list")
		javaList(p, 3, func(p *parcel.Parcel) {
			p.WriteInt32(parcel.ValString)
			p.WriteString16("a=1")
			p.WriteInt32(parcel.ValNull)
			p.WriteInt32(parcel.ValString)
			p.WriteString16("ü=null")
		})
		p.WriteString16("none")
		javaList(p, -1, func(*parcel.Parcel) {})
	})
	b, _ := readFixture(t, wire)
	v, _ := b.Get("result_settings_list")
	if got, ok := v.(BundleList); !ok || len(got) != 3 || got[0] != "a=1" || got[1] != nil || got[2] != "ü=null" {
		t.Fatalf("list = %#v", v)
	}
	if v, ok := b.Get("none"); !ok || v.(BundleList) != nil {
		t.Fatalf("null list = %#v", v)
	}
	if got := marshal(t, b); !bytes.Equal(got, wire) {
		t.Fatalf("round trip:\n got %x\nwant %x", got, wire)
	}

	// An undecoded element keeps the entry raw.
	wire = javaBundle(bundleMagic, 1, func(p *parcel.Parcel) {
		p.WriteString16("f")
		javaList(p, 1, func(p *parcel.Parcel) {
			p.WriteInt32(parcel.ValFloat)
			p.WriteInt32(0)
		})
	})
	b, _ = readFixture(t, wire)
	if len(b.Entries) != 0 || b.RawCount != 1 {
		t.Fatalf("entries = %#v, raw count %d", b.Entries, b.RawCount)
	}
	if got := marshal(t, b); !bytes.Equal(got, wire) {
		t.Fatalf("raw round trip:\n got %x\nwant %x", got, wire)
	}

	// A length prefix that disagrees with the list's own size is an error.
	bad := javaBundle(bundleMagic, 1, func(p *parcel.Parcel) {
		p.WriteString16("a")
		p.WriteInt32(parcel.ValList)
		p.WriteInt32(8)
		p.WriteInt32(1)
		p.WriteInt32(parcel.ValString)
		p.WriteString16("abc")
	})
	p := parcel.New()
	p.WriteRawBytes(bad)
	p.SetPosition(0)
	if _, err := ReadBundle(p); err == nil {
		t.Fatal("mismatched list length accepted")
	}
}
