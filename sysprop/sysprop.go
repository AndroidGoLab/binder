//go:build linux

// Package sysprop reads Android system properties in pure Go, without libc
// (binaries here build with CGO_ENABLED=0) and without forking `getprop`.
//
// It follows bionic's serialized property layout (Android 8+):
// /dev/__properties__/property_info maps a property name to its SELinux
// context through a trie (bionic PropertyInfoArea), and each context has a
// prop_area file under /dev/__properties__ holding a trie of prop_bt nodes
// with prop_info values (bionic system_properties/prop_area.cpp). A caller
// reads exactly the contexts its SELinux domain may read, as getprop does.
package sysprop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	// dir holds property_info and one prop_area file per context.
	dir = "/dev/__properties__"

	propertyInfoFile = "property_info"

	// PropertyInfoAreaHeader fields (bionic property_info_parser.h).
	infoMinVersionOffset   = 4
	infoContextsOffset     = 12
	infoRootOffset         = 20
	infoSupportedVersion   = 1
	noContext              = ^uint32(0)
	trieEntryContextOffset = 8

	// prop_area header: bytes_used, serial, magic, version, reserved[28].
	areaHeaderSize   = 128
	areaMagicOffset  = 8
	areaMagic        = 0x504f5250 // "PROP"
	areaVersion      = 0xfc6ed0ab
	areaVersionOff   = 12
	propBTNameOffset = 20 // namelen, prop, left, right, children
	// dirtyBackupOffset is where the writer keeps the old value while a
	// short property is rewritten (prop_area::dirty_backup_area, right
	// after the root prop_bt).
	dirtyBackupOffset = propBTNameOffset

	// prop_info: serial, value[PROP_VALUE_MAX] (or long_property), name.
	propValueMax       = 92
	propInfoNameOffset = 4 + propValueMax
	serialDirty        = 1
	serialLongFlag     = 1 << 16
	// longValueOffsetPos is long_property.offset within the value union,
	// after error_message[56]; the offset is relative to the prop_info.
	longValueOffsetPos = 4 + 56
)

// ErrNotFound reports a property that is not set.
var ErrNotFound = errors.New("property not found")

// Property is one name/value pair.
//
// Example: Property{Name: "ro.build.version.sdk", Value: "34"}.
type Property struct {
	Name  string
	Value string
}

// Properties is an open view of the device's property areas. Mapped areas
// are cached until Close; a Properties is not safe for concurrent use.
//
// Example: p, err := sysprop.Open(); defer p.Close(); sdk, err := p.Get("ro.build.version.sdk").
type Properties struct {
	info  mapped
	areas map[string]*mapped
}

// Open maps the property_info file.
//
// Example: p, err := sysprop.Open().
func Open() (*Properties, error) {
	info, err := mapFile(filepath.Join(dir, propertyInfoFile))
	if err != nil {
		return nil, err
	}
	p := &Properties{info: info, areas: map[string]*mapped{}}
	if v := info.u32(infoMinVersionOffset); v > infoSupportedVersion {
		_ = p.Close()
		return nil, fmt.Errorf("property_info minimum version %d is newer than supported %d", v, infoSupportedVersion)
	}
	return p, nil
}

// Close unmaps every mapped file.
//
// Example: defer p.Close().
func (p *Properties) Close() error {
	errs := []error{p.info.unmap()}
	for _, a := range p.areas {
		errs = append(errs, a.unmap())
	}
	p.areas = nil
	return errors.Join(errs...)
}

// Get returns the value of the named property, ErrNotFound when it is
// unset, or a wrapped os.ErrPermission when SELinux denies its context.
//
// Example: tz, err := p.Get("persist.sys.timezone").
func (p *Properties) Get(name string) (string, error) {
	ctxName, err := p.contextOf(name)
	if err != nil {
		return "", err
	}
	area, err := p.area(ctxName)
	if err != nil {
		return "", err
	}
	info, ok := area.find(name)
	switch {
	case area.err != nil:
		return "", area.err
	case !ok:
		return "", fmt.Errorf("%q: %w", name, ErrNotFound)
	}
	v := area.value(info)
	return v, area.err
}

// All returns every property readable by the caller, sorted by name like
// `getprop`; contexts SELinux denies are skipped, as getprop skips them.
//
// Example: props, err := p.All().
func (p *Properties) All() ([]Property, error) {
	var props []Property
	for _, ctxName := range p.contexts() {
		area, err := p.area(ctxName)
		switch {
		case err == nil:
		case errors.Is(err, os.ErrPermission):
			continue
		default:
			return nil, err
		}
		props = area.appendAll(props, 0)
		if area.err != nil {
			return nil, area.err
		}
	}
	if p.info.err != nil {
		return nil, p.info.err
	}
	sort.Slice(props, func(i, j int) bool { return props[i].Name < props[j].Name })
	return props, nil
}

// contexts lists the context names in property_info.
func (p *Properties) contexts() []string {
	table := p.info.u32(infoContextsOffset)
	n := p.info.u32(table)
	names := make([]string, 0, int(min(n, 1024)))
	for i := range n {
		names = append(names, p.info.cstr(p.info.u32(table+4+4*i)))
		if p.info.err != nil {
			break
		}
	}
	return names
}

// contextOf resolves the SELinux context holding a property, following
// bionic PropertyInfoArea::GetPropertyInfoIndexes: the deepest matching
// trie node's context, overridden by its matching prefix or exact entry.
func (p *Properties) contextOf(name string) (string, error) {
	a := &p.info
	ctx := noContext
	node := a.u32(infoRootOffset)
	rest := name
	for {
		if c := a.u32(a.u32(node) + trieEntryContextOffset); c != noContext {
			ctx = c
		}
		if c, ok := a.matchPrefix(node, rest); ok {
			ctx = c
		}
		dot := strings.IndexByte(rest, '.')
		if dot < 0 {
			break
		}
		child, ok := a.child(node, rest[:dot])
		if !ok {
			break
		}
		node, rest = child, rest[dot+1:]
	}
	e, exact := a.exactEntry(node, rest)
	switch {
	case exact:
		if c := a.u32(e + trieEntryContextOffset); c != noContext {
			ctx = c
		}
	default:
		if c, ok := a.matchPrefix(node, rest); ok {
			ctx = c
		}
	}
	if a.err != nil {
		return "", a.err
	}
	if ctx == noContext {
		return "", fmt.Errorf("%q: no property context", name)
	}
	table := a.u32(infoContextsOffset)
	ctxName := a.cstr(a.u32(table + 4 + 4*ctx))
	return ctxName, a.err
}

// area maps (once) the prop_area file of a context.
func (p *Properties) area(ctxName string) (*mapped, error) {
	if a, ok := p.areas[ctxName]; ok {
		return a, nil
	}
	if strings.ContainsRune(ctxName, '/') {
		return nil, fmt.Errorf("invalid property context %q", ctxName)
	}
	a, err := mapFile(filepath.Join(dir, ctxName))
	if err != nil {
		return nil, err
	}
	if m := a.u32(areaMagicOffset); m != areaMagic || a.u32(areaVersionOff) != areaVersion {
		_ = a.unmap()
		return nil, fmt.Errorf("%s: not a prop_area (magic %#x)", ctxName, m)
	}
	p.areas[ctxName] = &a
	return &a, nil
}

// mapped is a read-only file mapping. Accessors are bounds-checked and
// record the first out-of-range access in err (sticky), returning zero
// values so that corrupt offsets end traversals instead of panicking.
type mapped struct {
	b   []byte
	err error
}

// mapFile maps a whole file read-only and shared, as bionic does, so
// reads observe the property service's updates.
func mapFile(path string) (mapped, error) {
	f, err := os.Open(path)
	if err != nil {
		return mapped{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return mapped{}, err
	}
	b, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return mapped{}, &os.PathError{Op: "mmap", Path: path, Err: err}
	}
	return mapped{b: b}, nil
}

// unmap releases the mapping.
func (m *mapped) unmap() error {
	if m.b == nil {
		return nil
	}
	err := syscall.Munmap(m.b)
	m.b = nil
	return err
}

// u32 atomically loads the little-endian word at off; the property
// service updates serials and offsets concurrently.
func (m *mapped) u32(off uint32) uint32 {
	if off%4 != 0 || uint64(off)+4 > uint64(len(m.b)) {
		m.fail(off)
		return 0
	}
	return atomic.LoadUint32((*uint32)(unsafe.Pointer(&m.b[off])))
}

// cstr returns the NUL-terminated string at off.
func (m *mapped) cstr(off uint32) string {
	if uint64(off) >= uint64(len(m.b)) {
		m.fail(off)
		return ""
	}
	end := strings.IndexByte(unsafe.String(&m.b[off], len(m.b)-int(off)), 0)
	if end < 0 {
		m.fail(off)
		return ""
	}
	return string(m.b[off : int(off)+end])
}

// bytesAt returns n bytes at off.
func (m *mapped) bytesAt(off, n uint32) []byte {
	if uint64(off)+uint64(n) > uint64(len(m.b)) {
		m.fail(off)
		return nil
	}
	return m.b[off : off+n]
}

// fail records a corrupt-offset access unless an error is already recorded.
func (m *mapped) fail(off uint32) {
	if m.err == nil {
		m.err = fmt.Errorf("corrupt property file: offset %#x out of %d bytes", off, len(m.b))
	}
}

// TrieNodeInternal words: property_entry, num_child_nodes, child_nodes,
// num_prefixes, prefix_entries, num_exact_matches, exact_match_entries.
// PropertyEntry: name_offset, namelen, context_index, type_index.

// child returns node's child trie node named name.
func (m *mapped) child(node uint32, name string) (uint32, bool) {
	n, children := m.u32(node+4), m.u32(node+8)
	for i := range n {
		c := m.u32(children + 4*i)
		if m.cstr(m.u32(m.u32(c))) == name {
			return c, true
		}
		if m.err != nil {
			break
		}
	}
	return 0, false
}

// matchPrefix returns the context of node's first prefix entry matching
// rest (bionic CheckPrefixMatch: the first match ends the search).
func (m *mapped) matchPrefix(node uint32, rest string) (uint32, bool) {
	n, entries := m.u32(node+12), m.u32(node+16)
	for i := range n {
		e := m.u32(entries + 4*i)
		if strings.HasPrefix(rest, m.cstr(m.u32(e))) {
			c := m.u32(e + trieEntryContextOffset)
			return c, c != noContext
		}
		if m.err != nil {
			break
		}
	}
	return 0, false
}

// exactEntry returns the PropertyEntry of node's exact match for rest.
func (m *mapped) exactEntry(node uint32, rest string) (uint32, bool) {
	n, entries := m.u32(node+20), m.u32(node+24)
	for i := range n {
		e := m.u32(entries + 4*i)
		if m.cstr(m.u32(e)) == rest {
			return e, true
		}
		if m.err != nil {
			break
		}
	}
	return 0, false
}

// prop_area trie (prop_bt: namelen, prop, left, right, children, name);
// offsets are relative to the data after the header.

// btNameLen returns a prop_bt's name length.
func (m *mapped) btNameLen(bt uint32) uint32 { return m.u32(areaHeaderSize + bt) }

// btProp returns a prop_bt's prop_info offset, 0 when the node has no value.
func (m *mapped) btProp(bt uint32) uint32 { return m.u32(areaHeaderSize + bt + 4) }

// btLeft returns the sibling ordered before bt, 0 when none.
func (m *mapped) btLeft(bt uint32) uint32 { return m.u32(areaHeaderSize + bt + 8) }

// btRight returns the sibling ordered after bt, 0 when none.
func (m *mapped) btRight(bt uint32) uint32 { return m.u32(areaHeaderSize + bt + 12) }

// btChildren returns the root of bt's child sibling tree, 0 when none.
func (m *mapped) btChildren(bt uint32) uint32 { return m.u32(areaHeaderSize + bt + 16) }

// btName returns a prop_bt's name component.
func (m *mapped) btName(bt uint32) string {
	return string(m.bytesAt(areaHeaderSize+bt+propBTNameOffset, m.btNameLen(bt)))
}

// find returns the prop_info offset of name (prop_area::find_property).
func (m *mapped) find(name string) (uint32, bool) {
	bt := uint32(0)
	for _, comp := range strings.Split(name, ".") {
		bt = m.findSibling(m.btChildren(bt), comp)
		if bt == 0 || m.err != nil {
			return 0, false
		}
	}
	info := m.btProp(bt)
	return info, info != 0
}

// findSibling searches the binary tree of siblings rooted at bt, ordered by
// name length, then bytes; it returns 0 when comp is absent.
func (m *mapped) findSibling(bt uint32, comp string) uint32 {
	for bt != 0 && m.err == nil {
		cur := m.btName(bt)
		switch {
		case comp == cur:
			return bt
		case len(comp) < len(cur) || (len(comp) == len(cur) && comp < cur):
			bt = m.btLeft(bt)
		default:
			bt = m.btRight(bt)
		}
	}
	return 0
}

// value reads a prop_info value with bionic's seqlock protocol
// (SystemProperties::ReadMutablePropertyValue): copy, then accept the copy
// only if the serial did not change; while the dirty bit is set the
// previous value lives in the dirty backup area.
func (m *mapped) value(info uint32) string {
	base := areaHeaderSize + info
	for m.err == nil {
		serial := m.u32(base)
		if serial&serialLongFlag != 0 {
			// Long values are read-only properties, never rewritten.
			return m.cstr(base + m.u32(base+longValueOffsetPos))
		}
		src := base + 4
		if serial&serialDirty != 0 {
			src = areaHeaderSize + dirtyBackupOffset
		}
		v := string(m.bytesAt(src, serial>>24))
		if m.u32(base) == serial {
			return v
		}
	}
	return ""
}

// appendAll appends every property under bt in tree order.
func (m *mapped) appendAll(props []Property, bt uint32) []Property {
	if m.err != nil {
		return props
	}
	if l := m.btLeft(bt); l != 0 {
		props = m.appendAll(props, l)
	}
	if info := m.btProp(bt); info != 0 {
		props = append(props, Property{
			Name:  m.cstr(areaHeaderSize + info + propInfoNameOffset),
			Value: m.value(info),
		})
	}
	if c := m.btChildren(bt); c != 0 {
		props = m.appendAll(props, c)
	}
	if r := m.btRight(bt); r != 0 {
		props = m.appendAll(props, r)
	}
	return props
}
