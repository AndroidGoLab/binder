package bootstrap

import (
	"crypto/sha1"
	"encoding/binary"
	"testing"
)

// indexFixture creates a version-three index with exact stage and extended bits.
//
// Example: an empty-blob OID can coexist with intent-to-add.
func indexFixture(
	flags uint16,
	extended uint16,
) []byte {
	out := make([]byte, 12)
	copy(out, "DIRC")
	binary.BigEndian.PutUint32(out[4:], 3)
	binary.BigEndian.PutUint32(out[8:], 1)
	entry := make([]byte, 64)
	binary.BigEndian.PutUint32(entry[24:], 0100644)
	binary.BigEndian.PutUint16(entry[60:], flags|0x4000|1)
	binary.BigEndian.PutUint16(entry[62:], extended)
	entry = append(entry, 'a', 0)
	for len(entry)%8 != 0 { entry = append(entry, 0) }
	out = append(out, entry...)
	digest := sha1.Sum(out)
	return append(out, digest[:]...)
}

// TestDecodeRawIndex preserves flags and conflict stages instead of flattening.
//
// Example: stage two with both extended bits remains distinguishable.
func TestDecodeRawIndex(t *testing.T) {
	t.Parallel()
	view, err := DecodeRawIndex(indexFixture(2<<12, 0x6000), "sha1")
	if err != nil { t.Fatal(err) }
	if len(view.Entries) != 1 { t.Fatal("lost entry") }
	entry := view.Entries[0]
	if entry.Stage != 2 || entry.ExtendedFlags != 0x6000 || string(entry.Path) != "a" { t.Fatalf("lost semantics: %+v", entry) }
	bad := indexFixture(0, 0)
	bad[20] ^= 1
	if _, err := DecodeRawIndex(bad, "sha1"); err == nil { t.Fatal("accepted corrupt index checksum") }
}
