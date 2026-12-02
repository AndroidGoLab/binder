package parcel

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"unicode/utf16"
)

const (
	// maxStringChars is the maximum number of UTF-16 code units (or bytes for
	// UTF-8 strings) allowed when reading strings from a parcel. The binder
	// transaction limit is 1MB, so a string cannot validly contain more than
	// 512K UTF-16 chars (1MB / 2 bytes per char). This guards against OOM
	// from malicious or corrupted parcels.
	maxStringChars = 512 * 1024
)

// WriteString16 writes a string in UTF-16LE wire format.
// Writes int32 char count (number of UTF-16 code units),
// then UTF-16LE encoded data with a null terminator, padded to 4 bytes.
// An empty string writes length 0 followed by a UTF-16 null terminator.
// Use WriteNullString16 to write a null sentinel (-1 length).
func (p *Parcel) WriteString16(
	s string,
) {
	runes := []rune(s)
	encoded := utf16.Encode(runes)
	charCount := len(encoded)

	// Silently drop strings exceeding int32 max UTF-16 code units.
	// In practice, Go strings cannot reach this size on any real system.
	if charCount > math.MaxInt32 {
		return
	}

	p.WriteInt32(int32(charCount))

	// Write UTF-16LE encoded data plus null terminator.
	dataBytes := (charCount + 1) * 2
	buf := p.grow(dataBytes)
	for i, u := range encoded {
		binary.LittleEndian.PutUint16(buf[i*2:], u)
	}
	// Null terminator.
	binary.LittleEndian.PutUint16(buf[charCount*2:], 0)
}

// WriteNullString16 writes a null string sentinel (-1 length) in UTF-16LE wire format.
func (p *Parcel) WriteNullString16() {
	p.WriteInt32(-1)
}

// WriteNullableString16 writes a nullable string in UTF-16LE wire format.
// If s is nil, writes a null sentinel (-1). Otherwise writes the string.
func (p *Parcel) WriteNullableString16(s *string) {
	if s == nil {
		p.WriteNullString16()
		return
	}
	p.WriteString16(*s)
}

// ReadString16 reads a string in UTF-16LE wire format.
// Reads int32 char count. If -1, returns empty string.
// Then reads (charCount+1)*2 bytes (including null terminator), padded to 4 bytes.
func (p *Parcel) ReadString16() (string, error) {
	charCount, err := p.ReadInt32()
	if err != nil {
		return "", err
	}

	if charCount < 0 {
		// Null string on the wire (charCount == -1). Returns empty string
		// because Go strings cannot represent null. Use ReadNullableString16
		// to distinguish null from empty.
		return "", nil
	}

	if int(charCount) > maxStringChars {
		return "", fmt.Errorf("parcel: ReadString16 charCount %d exceeds limit %d", charCount, maxStringChars)
	}

	// Read (charCount+1)*2 bytes for data plus null terminator.
	dataBytes := (int(charCount) + 1) * 2
	b, err := p.read(dataBytes)
	if err != nil {
		return "", err
	}

	units := make([]uint16, charCount)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[i*2:])
	}

	return string(utf16.Decode(units)), nil
}

// ReadNullableString16 reads a string in UTF-16LE wire format,
// distinguishing null from empty. Returns nil for null strings
// (charCount == -1) and a pointer to the string value otherwise.
func (p *Parcel) ReadNullableString16() (*string, error) {
	charCount, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}

	if charCount < 0 {
		return nil, nil
	}

	if int(charCount) > maxStringChars {
		return nil, fmt.Errorf("parcel: ReadNullableString16 charCount %d exceeds limit %d", charCount, maxStringChars)
	}

	// Read (charCount+1)*2 bytes for data plus null terminator.
	dataBytes := (int(charCount) + 1) * 2
	b, err := p.read(dataBytes)
	if err != nil {
		return nil, err
	}

	units := make([]uint16, charCount)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[i*2:])
	}

	s := string(utf16.Decode(units))
	return &s, nil
}

// WriteString writes a string in UTF-8 wire format (for @utf8InCpp).
// Writes int32 byte length, then UTF-8 bytes with a null terminator,
// padded to 4 bytes. An empty string writes length 0 followed by a null byte.
// Use WriteNullString to write a null sentinel (-1 length).
func (p *Parcel) WriteString(
	s string,
) {
	byteLen := len(s)

	// Silently drop strings exceeding int32 max bytes.
	// In practice, Go strings cannot reach this size on any real system.
	if byteLen > math.MaxInt32 {
		return
	}

	p.WriteInt32(int32(byteLen))

	// Write UTF-8 bytes plus null terminator.
	buf := p.grow(byteLen + 1)
	copy(buf[:byteLen], s)
	buf[byteLen] = 0
}

// WriteNullString writes a null string sentinel (-1 length) in UTF-8 wire format.
func (p *Parcel) WriteNullString() {
	p.WriteInt32(-1)
}

// WriteNullableString writes a nullable string in UTF-8 wire format.
// If s is nil, writes a null sentinel (-1). Otherwise writes the string.
func (p *Parcel) WriteNullableString(s *string) {
	if s == nil {
		p.WriteNullString()
		return
	}
	p.WriteString(*s)
}

// ReadString reads a string in UTF-8 wire format (for @utf8InCpp).
// Reads int32 byte length. If -1, returns empty string.
// Then reads byteLen+1 bytes (including null terminator), padded to 4 bytes.
//
// Example: a null String8 is read as an empty Go string when nullness is immaterial.
func (p *Parcel) ReadString() (string, error) {
	value, _, err := p.ReadString8Value()
	return value, err
}

// ReadNullableString reads a string in UTF-8 wire format,
// distinguishing null from empty. Returns nil for null strings
// (byteLen < 0) and a pointer to the string value otherwise.
//
// Example: a present empty String8 returns a pointer to an empty string, not nil.
func (p *Parcel) ReadNullableString() (*string, error) {
	value, isNull, err := p.ReadString8Value()
	if err != nil || isNull {
		return nil, err
	}
	return &value, nil
}

// ReadString8Value decodes an Android UTF-8 string and reports wire nullness.
//
// Example: a present empty string returns "", false, nil.
func (p *Parcel) ReadString8Value() (value string, isNull bool, err error) {
	byteLen, err := p.ReadInt32()
	switch {
	case err != nil:
		return "", false, err
	case byteLen < 0:
		return "", true, nil
	case int(byteLen) > maxStringChars*4:
		return "", false, fmt.Errorf("parcel: String8 byte length %d exceeds limit %d", byteLen, maxStringChars*4)
	}
	b, err := p.read(int(byteLen) + 1)
	if err != nil {
		return "", false, err
	}
	return string(b[:byteLen]), false, nil
}

// WriteString8Array writes a nullable array of nullable Android UTF-8 strings.
//
// Example: ComponentInfo attribution tags distinguish nil from an empty array.
func (p *Parcel) WriteString8Array(values []*string) error {
	if values == nil {
		p.WriteInt32(-1)
		return nil
	}
	if len(values) > maxStringChars {
		return fmt.Errorf("parcel: string8 array count %d exceeds limit", len(values))
	}
	p.WriteInt32(int32(len(values)))
	for _, value := range values {
		p.WriteNullableString(value)
	}
	return nil
}

// ReadString8Array reads a nullable array of nullable Android UTF-8 strings.
//
// Example: retain a null attribution tag separately from an empty tag.
func (p *Parcel) ReadString8Array() ([]*string, error) {
	count, err := p.ReadInt32()
	switch {
	case err != nil:
		return nil, err
	case count == -1:
		return nil, nil
	case count < -1 || count > maxStringChars || int(count) > (p.Len()-p.Position())/4:
		return nil, fmt.Errorf("parcel: invalid string8 array count %d", count)
	}
	values := make([]*string, count)
	for i := range values {
		values[i], err = p.ReadNullableString()
		if err != nil {
			return nil, fmt.Errorf("parcel: string8 array index %d: %w", i, err)
		}
	}
	return values, nil
}

// WriteString16Set writes Android's ordered wire representation of a nullable set.
//
// Example: no embedding certificates write the null set marker.
func (p *Parcel) WriteString16Set(values []*string) error {
	if values == nil {
		p.WriteInt32(-1)
		return nil
	}
	if len(values) > maxStringChars {
		return fmt.Errorf("parcel: string16 set count %d exceeds limit", len(values))
	}
	if !uniqueStringSet(values) {
		return fmt.Errorf("parcel: duplicate string16 set value")
	}
	p.WriteInt32(int32(len(values)))
	for _, value := range values {
		p.WriteNullableString16(value)
	}
	return nil
}

// ReadString16Set reads the Android set framing and preserves its member order.
//
// Example: an explicitly empty set is distinct from a null set on the wire.
func (p *Parcel) ReadString16Set() ([]*string, error) {
	count, err := p.ReadInt32()
	switch {
	case err != nil:
		return nil, err
	case count == -1:
		return nil, nil
	case count < -1 || count > maxStringChars || int(count) > (p.Len()-p.Position())/4:
		return nil, fmt.Errorf("parcel: invalid string16 set count %d", count)
	}
	values := make([]*string, count)
	for i := range values {
		values[i], err = p.ReadNullableString16()
		if err != nil {
			return nil, fmt.Errorf("parcel: string16 set index %d: %w", i, err)
		}
	}
	if !uniqueStringSet(values) {
		return nil, fmt.Errorf("parcel: duplicate string16 set value")
	}
	return values, nil
}

// uniqueStringSet checks value identity, including one possible null element.
//
// Example: separate pointers to the same certificate are duplicates.
func uniqueStringSet(values []*string) bool {
	if len(values) < 2 {
		return true
	}
	seen := make(map[string]bool, len(values))
	null := false
	for _, value := range values {
		if value == nil {
			if null {
				return false
			}
			null = true
			continue
		}
		if seen[*value] {
			return false
		}
		seen[*value] = true
	}
	return true
}

// WriteStringList writes a list of strings in the format used by Java's
// Parcel.writeStringList: int32 count (or -1 for nil), then count strings
// each written via writeString (UTF-16LE wire format, i.e. WriteString16).
func (p *Parcel) WriteStringList(
	items []string,
) {
	if items == nil {
		p.WriteInt32(-1)
		return
	}
	p.WriteInt32(int32(len(items)))
	for _, s := range items {
		p.WriteString16(s)
	}
}

// ReadStringList reads a list of strings written by Java's
// Parcel.writeStringList (or createStringArrayList).
// Returns nil for a null list (count == -1).
func (p *Parcel) ReadStringList() ([]string, error) {
	count, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if count < 0 {
		return nil, nil
	}
	if int(count) > maxStringChars {
		return nil, fmt.Errorf("parcel: ReadStringList count %d exceeds limit %d", count, maxStringChars)
	}
	items := make([]string, count)
	for i := range items {
		s, err := p.ReadString16()
		if err != nil {
			return nil, fmt.Errorf("parcel: ReadStringList[%d]: %w", i, err)
		}
		items[i] = s
	}
	return items, nil
}

// WriteCString writes a null-terminated C string (no length prefix).
// The string data plus its null terminator are padded to 4-byte alignment.
// This matches C++ Parcel::writeCString.
func (p *Parcel) WriteCString(s string) {
	n := len(s) + 1 // include null terminator
	buf := p.grow(n)
	copy(buf[:len(s)], s)
	buf[len(s)] = 0
}

// ReadCString reads a null-terminated C string (no length prefix).
// Scans forward from the current position for a null byte, then advances
// the position past the null byte, padded to 4-byte alignment.
// This matches C++ Parcel::readCString.
func (p *Parcel) ReadCString() (string, error) {
	if p.pos >= p.Len() {
		return "", fmt.Errorf("parcel: ReadCString at end of parcel")
	}
	avail := p.Data()[p.pos:p.Len()]
	idx := bytes.IndexByte(avail, 0)
	if idx < 0 {
		return "", fmt.Errorf("parcel: ReadCString no null terminator found")
	}
	s := string(avail[:idx])
	// Advance position past the null terminator, padded to 4 bytes.
	raw := idx + 1
	aligned := (raw + 3) &^ 3
	p.SetPosition(p.pos + aligned)
	return s, nil
}
