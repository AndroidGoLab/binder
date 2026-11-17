package bootstrap

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
)

// semanticOrder sorts byte paths and then conflict stage without normalization.
//
// Example: stages one, two and three remain separate for the same path.
type semanticOrder []SemanticEntry

// Len returns the number of staged entries.
//
// Example: sort.Sort uses Len to bound comparisons.
func (e semanticOrder) Len() int { return len(e) }

// Less compares Git byte-path ordering followed by stage ordering.
//
// Example: invalid UTF-8 is compared as bytes, not replacement runes.
func (e semanticOrder) Less(
	i int,
	j int,
) bool {
	comparison := bytes.Compare(e[i].Path, e[j].Path)
	if comparison == 0 { return e[i].Stage < e[j].Stage }
	return comparison < 0
}

// Swap exchanges two entries during canonical sorting.
//
// Example: sort.Sort moves complete flag/owner records together.
func (e semanticOrder) Swap(i, j int) { e[i], e[j] = e[j], e[i] }

// applyBitmap marks selected shared entries from one serialized EWAH bitmap.
// Bounds are limited by the captured shared index, not attacker-sized lengths.
//
// Example: delete and replacement bitmaps set distinct bits in the same array.
func applyBitmap(
	data []byte,
	marks []byte,
	marker byte,
) (int, error) {
	if len(data) < 12 { return 0, errors.New("truncated split bitmap") }
	bitCount := uint64(binary.BigEndian.Uint32(data[:4]))
	wordCount := uint64(binary.BigEndian.Uint32(data[4:8]))
	if bitCount > uint64(len(marks)) || wordCount > uint64((len(data)-12)/8) { return 0, errors.New("split bitmap exceeds captured entries or bytes") }
	lastRLW := uint64(binary.BigEndian.Uint32(data[8+wordCount*8:12+wordCount*8]))
	if wordCount == 0 || lastRLW >= wordCount { return 0, errors.New("invalid split bitmap run pointer") }
	limitWords := (bitCount+63)/64
	position := uint64(0)
	wordPosition := uint64(0)
	var observedLast uint64
	for wordPosition < wordCount {
		observedLast = wordPosition
		header := binary.BigEndian.Uint64(data[8+wordPosition*8:16+wordPosition*8])
		wordPosition++
		runWords := (header>>1)&0xffffffff
		literals := header>>33
		if runWords > limitWords || position > limitWords-runWords || literals > wordCount-wordPosition { return 0, errors.New("invalid split bitmap run") }
		if header&1 != 0 {
			for bit := position*64; bit < (position+runWords)*64 && bit < bitCount; bit++ { marks[bit] |= marker }
		}
		position += runWords
		if literals > limitWords || position > limitWords-literals { return 0, errors.New("split bitmap literal exceeds entries") }
		for literal := uint64(0); literal < literals; literal++ {
			word := binary.BigEndian.Uint64(data[8+wordPosition*8:16+wordPosition*8])
			wordPosition++
			for bit := uint64(0); bit < 64; bit++ {
				if word&(uint64(1)<<bit) == 0 { continue }
				index := position*64+bit
				if index >= bitCount { return 0, errors.New("set split bitmap padding bit") }
				marks[index] |= marker
			}
			position++
		}
	}
	if observedLast != lastRLW { return 0, errors.New("split bitmap last-run pointer mismatch") }
	return int(12+wordCount*8), nil
}

// MergeSplitEntries resolves shared/delta entry semantics without reopening Git.
// Callers first checksum-validate both captured files and bind shared identity
// against delta.SharedOID. This function preserves flags/stages/modes/owners;
// sparse entries remain sparse until their captured tree objects are expanded.
//
// Example: a replacement with an empty stored pathname inherits the shared path.
func MergeSplitEntries(
	shared RawIndex,
	delta RawIndex,
	format string,
) ([]SemanticEntry, error) {
	if delta.SharedOID == "" { return delta.Entries, nil }
	width, err := indexDigest(nil, format)
	if err != nil { return nil, err }
	payload := delta.Extensions["link"]
	if len(payload) < len(width) { return nil, errors.New("missing split link payload") }
	payload = payload[len(width):]
	marks := make([]byte, len(shared.Entries))
	used, err := applyBitmap(payload, marks, 1)
	if err != nil { return nil, fmt.Errorf("split delete bitmap: %w", err) }
	payload = payload[used:]
	used, err = applyBitmap(payload, marks, 2)
	if err != nil { return nil, fmt.Errorf("split replace bitmap: %w", err) }
	if used != len(payload) { return nil, errors.New("trailing split bitmap bytes") }
	entries := make([]SemanticEntry, 0, len(shared.Entries)+len(delta.Entries))
	replacement := 0
	for i, entry := range shared.Entries {
		if marks[i]&2 != 0 {
			if replacement >= len(delta.Entries) { return nil, errors.New("split replacements exceed delta entries") }
			next := delta.Entries[replacement]
			replacement++
			if len(next.Path) == 0 { next.Path = entry.Path }
			entry = next
		}
		if marks[i]&1 == 0 { entries = append(entries, entry) }
	}
	entries = append(entries, delta.Entries[replacement:]...)
	for _, entry := range entries {
		if len(entry.Path) == 0 { return nil, errors.New("unresolved empty split-index path") }
	}
	sort.Sort(semanticOrder(entries))
	for i := 1; i < len(entries); i++ {
		if bytes.Equal(entries[i-1].Path, entries[i].Path) && entries[i-1].Stage == entries[i].Stage { return nil, errors.New("duplicate merged index stage") }
	}
	return entries, nil
}

// ResolveCapturedIndex validates original/shared bytes and resolves one generation.
// The caller reads only owned capture files; no path discovery or Git query occurs.
//
// Example: checker validation derives manifest entry semantics from raw captures.
func ResolveCapturedIndex(
	indexData []byte,
	sharedData []byte,
	format string,
) ([]SemanticEntry, error) {
	delta, err := DecodeRawIndex(indexData, format)
	if err != nil { return nil, err }
	if delta.SharedOID == "" {
		if len(sharedData) != 0 { return nil, errors.New("unexpected shared-index capture") }
		return delta.Entries, nil
	}
	shared, err := DecodeRawIndex(sharedData, format)
	if err != nil { return nil, err }
	width := len(delta.SharedOID)/2
	if hex.EncodeToString(sharedData[len(sharedData)-width:]) != delta.SharedOID { return nil, errors.New("shared-index capture identity mismatch") }
	if shared.SharedOID != "" { return nil, errors.New("nested shared-index dependency") }
	return MergeSplitEntries(shared, delta, format)
}
