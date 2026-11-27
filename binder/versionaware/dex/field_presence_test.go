package dex

import (
	"archive/zip"
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// buildFieldDEX builds a minimal DEX whose string_ids, type_ids and
// field_ids follow the format's sort rules. fields are (class descriptor,
// field name) pairs; each field's type is "I".
func buildFieldDEX(t *testing.T, fields [][2]string) []byte {
	t.Helper()
	strSet := map[string]bool{"I": true}
	for _, fl := range fields {
		strSet[fl[0]], strSet[fl[1]] = true, true
	}
	strs := make([]string, 0, len(strSet))
	for s := range strSet {
		strs = append(strs, s)
	}
	sort.Strings(strs)
	strIdx := map[string]uint32{}
	for i, s := range strs {
		strIdx[s] = uint32(i)
	}
	var typeStrs []uint32
	typeSeen := map[uint32]bool{}
	addType := func(s string) {
		if i := strIdx[s]; !typeSeen[i] {
			typeSeen[i] = true
			typeStrs = append(typeStrs, i)
		}
	}
	addType("I")
	for _, fl := range fields {
		addType(fl[0])
	}
	sort.Slice(typeStrs, func(a, b int) bool { return typeStrs[a] < typeStrs[b] })
	typeIdx := map[uint32]uint16{}
	for i, s := range typeStrs {
		typeIdx[s] = uint16(i)
	}
	type fid struct {
		class, typ uint16
		name       uint32
	}
	var fids []fid
	for _, fl := range fields {
		fids = append(fids, fid{typeIdx[strIdx[fl[0]]], typeIdx[strIdx["I"]], strIdx[fl[1]]})
	}
	sort.Slice(fids, func(a, b int) bool {
		if fids[a].class != fids[b].class {
			return fids[a].class < fids[b].class
		}
		return fids[a].name < fids[b].name
	})

	stringIDsOff := uint32(headerSize)
	typeIDsOff := stringIDsOff + uint32(len(strs))*stringIDItemSize
	fieldIDsOff := typeIDsOff + uint32(len(typeStrs))*typeIDItemSize
	dataOff := fieldIDsOff + uint32(len(fids))*fieldIDItemSize

	out := make([]byte, dataOff)
	copy(out, "dex\n035\x00")
	put := func(off, v uint32) { binary.LittleEndian.PutUint32(out[off:], v) }
	put(offStringIDsSize, uint32(len(strs)))
	put(offStringIDsOff, stringIDsOff)
	put(offTypeIDsSize, uint32(len(typeStrs)))
	put(offTypeIDsOff, typeIDsOff)
	put(offFieldIDsSize, uint32(len(fids)))
	put(offFieldIDsOff, fieldIDsOff)
	for i, s := range strs {
		put(stringIDsOff+uint32(i)*stringIDItemSize, uint32(len(out)))
		out = append(out, byte(len(s)))
		out = append(out, s...)
		out = append(out, 0)
	}
	for i, s := range typeStrs {
		put(typeIDsOff+uint32(i)*typeIDItemSize, s)
	}
	for i, f := range fids {
		off := fieldIDsOff + uint32(i)*fieldIDItemSize
		binary.LittleEndian.PutUint16(out[off:], f.class)
		binary.LittleEndian.PutUint16(out[off+2:], f.typ)
		put(off+4, f.name)
	}
	return out
}

const intent = "Landroid/content/Intent;"

func TestHasFieldInDEX(t *testing.T) {
	t.Parallel()
	qpr3 := buildFieldDEX(t, [][2]string{
		{"Landroid/content/ComponentName;", "mClass"},
		{intent, "mAction"},
		{intent, "mExtendedFlags"},
		{intent, "mFlags"},
		{"Landroid/net/Uri;", "EMPTY"},
	})
	qpr2 := buildFieldDEX(t, [][2]string{
		{"Landroid/content/ComponentName;", "mClass"},
		{intent, "mAction"},
		{intent, "mFlags"},
		// The name exists, but on another class.
		{"Landroid/content/pm/ActivityInfo;", "mExtendedFlags"},
	})
	noClass := buildFieldDEX(t, [][2]string{{"Landroid/net/Uri;", "mExtendedFlags"}})
	for _, tc := range []struct {
		name string
		dex  []byte
		want bool
	}{
		{"present", qpr3, true},
		{"class without the field", qpr2, false},
		{"class absent", noClass, false},
	} {
		got, err := HasFieldInDEX(tc.dex, intent, "mExtendedFlags")
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
	if _, err := HasFieldInDEX([]byte("not a dex"), intent, "mFlags"); err == nil {
		t.Error("bad DEX accepted")
	}
}

func TestHasFieldInJAR(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "framework.jar")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, dex := range map[string][]byte{
		"classes.dex":  buildFieldDEX(t, [][2]string{{"Landroid/net/Uri;", "EMPTY"}}),
		"classes2.dex": buildFieldDEX(t, [][2]string{{intent, "mExtendedFlags"}}),
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(dex); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got, err := HasFieldInJAR(path, intent, "mExtendedFlags"); err != nil || !got {
		t.Fatalf("second dex: got %v, %v", got, err)
	}
	if got, err := HasFieldInJAR(path, intent, "mCreatorTokenInfo"); err != nil || got {
		t.Fatalf("absent field: got %v, %v", got, err)
	}
	if _, err := HasFieldInJAR(filepath.Join(t.TempDir(), "missing.jar"), intent, "x"); err == nil {
		t.Fatal("missing JAR accepted")
	}
}
