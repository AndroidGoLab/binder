package dex

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// HasFieldInJAR reports whether any classes*.dex in the JAR has a field_id
// for the field named field of the class with type descriptor class (for
// example "Landroid/content/Intent;").
//
// Each DEX is searched by binary search over its sorted string_ids,
// type_ids and field_ids, so no table is built. A JAR that cannot be opened
// or a DEX that cannot be parsed returns an error: the caller treats the
// presence as unknown.
func HasFieldInJAR(path, class, field string) (bool, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return false, fmt.Errorf("opening JAR %q: %w", path, err)
	}
	defer zr.Close()

	var buf []byte
	for _, zf := range zr.File {
		if !strings.HasSuffix(zf.Name, ".dex") {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return false, fmt.Errorf("opening %q in JAR: %w", zf.Name, err)
		}
		needed := int(zf.UncompressedSize64)
		if needed > len(buf) {
			buf = make([]byte, needed)
		}
		n, err := readFull(rc, buf[:needed])
		rc.Close()
		if err != nil {
			return false, fmt.Errorf("reading %q from JAR: %w", zf.Name, err)
		}
		found, err := HasFieldInDEX(buf[:n], class, field)
		if err != nil {
			return false, fmt.Errorf("parsing %q: %w", zf.Name, err)
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// HasFieldInDEX reports whether the DEX has a field_id for class.field.
func HasFieldInDEX(data []byte, class, field string) (bool, error) {
	f, err := parseDEXFile(data)
	if err != nil {
		return false, err
	}
	classStr, ok, err := f.findString([]byte(class))
	if err != nil || !ok {
		return false, err
	}
	nameStr, ok, err := f.findString([]byte(field))
	if err != nil || !ok {
		return false, err
	}
	classType, ok, err := f.findType(classStr)
	if err != nil || !ok {
		return false, err
	}
	return f.hasFieldID(classType, nameStr)
}

// findString binary-searches string_ids, which the DEX format sorts by
// UTF-16 code point; plain byte order agrees for the ASCII identifiers
// searched here.
func (f *dexFile) findString(s []byte) (uint32, bool, error) {
	var searchErr error
	i := sort.Search(int(f.stringIDsSize), func(i int) bool {
		b, err := f.readStringBytes(uint32(i))
		if err != nil {
			searchErr = err
			return true
		}
		return bytes.Compare(b, s) >= 0
	})
	if searchErr != nil {
		return 0, false, searchErr
	}
	if i == int(f.stringIDsSize) {
		return 0, false, nil
	}
	b, err := f.readStringBytes(uint32(i))
	if err != nil {
		return 0, false, err
	}
	return uint32(i), bytes.Equal(b, s), nil
}

// findType binary-searches type_ids, sorted by descriptor string index.
func (f *dexFile) findType(stringIdx uint32) (uint32, bool, error) {
	at := func(i int) uint32 {
		return binary.LittleEndian.Uint32(f.data[uint64(f.typeIDsOff)+uint64(i)*typeIDItemSize:])
	}
	i := sort.Search(int(f.typeIDsSize), func(i int) bool { return at(i) >= stringIdx })
	if i == int(f.typeIDsSize) || at(i) != stringIdx {
		return 0, false, nil
	}
	return uint32(i), true, nil
}

// hasFieldID binary-searches field_ids, sorted by (class, name, type).
func (f *dexFile) hasFieldID(classType, nameStr uint32) (bool, error) {
	var searchErr error
	i := sort.Search(int(f.fieldIDsSize), func(i int) bool {
		id, err := f.readFieldID(uint32(i))
		if err != nil {
			searchErr = err
			return true
		}
		if uint32(id.classIdx) != classType {
			return uint32(id.classIdx) > classType
		}
		return id.nameIdx >= nameStr
	})
	if searchErr != nil {
		return false, searchErr
	}
	if i == int(f.fieldIDsSize) {
		return false, nil
	}
	id, err := f.readFieldID(uint32(i))
	if err != nil {
		return false, err
	}
	return uint32(id.classIdx) == classType && id.nameIdx == nameStr, nil
}
