package bootstrap

import (
	"encoding/binary"
	"testing"
)

// bitmapFixture encodes one literal EWAH word for a small shared index.
//
// Example: bit zero selects the first shared entry.
func bitmapFixture(word uint64) []byte {
	out := make([]byte, 28)
	binary.BigEndian.PutUint32(out, 2)
	binary.BigEndian.PutUint32(out[4:], 2)
	binary.BigEndian.PutUint64(out[8:], uint64(1)<<33)
	binary.BigEndian.PutUint64(out[16:], word)
	return out
}

// TestMergeSplitEntries resolves the captured generation without source rereads.
//
// Example: replacing index position zero inherits its path and retains new flags.
func TestMergeSplitEntries(t *testing.T) {
	t.Parallel()
	shared := RawIndex{Entries: []SemanticEntry{{Path: []byte("a"), OID: "old-a"}, {Path: []byte("b"), OID: "old-b"}}}
	payload := append(make([]byte, 20), bitmapFixture(2)...)
	payload = append(payload, bitmapFixture(1)...)
	delta := RawIndex{SharedOID: "dependency", Extensions: map[string][]byte{"link": payload}, Entries: []SemanticEntry{{OID: "new-a", ExtendedFlags: 0x2000}, {Path: []byte("c"), OID: "new-c"}}}
	entries, err := MergeSplitEntries(shared, delta, "sha1")
	if err != nil { t.Fatal(err) }
	if len(entries) != 2 || string(entries[0].Path) != "a" || entries[0].OID != "new-a" || entries[0].ExtendedFlags != 0x2000 || string(entries[1].Path) != "c" { t.Fatalf("wrong merged semantics %+v", entries) }
	delta.Extensions["link"] = payload[:len(payload)-1]
	if _, err := MergeSplitEntries(shared, delta, "sha1"); err == nil { t.Fatal("accepted truncated dependency bitmap") }
}
