//go:build linux

package sysprop

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// areaBuilder lays out a prop_area file the way bionic's prop_area does.
type areaBuilder struct{ data []byte }

func newAreaBuilder() *areaBuilder {
	b := &areaBuilder{data: make([]byte, areaHeaderSize)}
	binary.LittleEndian.PutUint32(b.data[areaMagicOffset:], areaMagic)
	binary.LittleEndian.PutUint32(b.data[areaVersionOff:], areaVersion)
	b.node("")                                   // root prop_bt at data offset 0
	b.data = append(b.data, make([]byte, 92)...) // dirty backup area
	return b
}

func (b *areaBuilder) align() {
	for len(b.data)%4 != 0 {
		b.data = append(b.data, 0)
	}
}

func (b *areaBuilder) put(at, field, v uint32) {
	binary.LittleEndian.PutUint32(b.data[areaHeaderSize+at+field:], v)
}

func (b *areaBuilder) node(name string) uint32 {
	off := uint32(len(b.data) - areaHeaderSize)
	b.data = binary.LittleEndian.AppendUint32(b.data, uint32(len(name)))
	b.data = append(b.data, make([]byte, 16)...)
	b.data = append(append(b.data, name...), 0)
	b.align()
	return off
}

func (b *areaBuilder) info(name, value string, long bool) uint32 {
	off := uint32(len(b.data) - areaHeaderSize)
	serial := uint32(len(value)) << 24
	if long {
		serial = serialLongFlag
	}
	b.data = binary.LittleEndian.AppendUint32(b.data, serial)
	val := make([]byte, propValueMax)
	if !long {
		copy(val, value)
	}
	b.data = append(b.data, val...)
	b.data = append(append(b.data, name...), 0)
	b.align()
	if long {
		b.put(off, longValueOffsetPos, uint32(len(b.data)-areaHeaderSize)-off)
		b.data = append(append(b.data, value...), 0)
		b.align()
	}
	return off
}

func TestAreaFindValueAndWalk(t *testing.T) {
	b := newAreaBuilder()
	a := b.node("a")
	ab := b.node("b")
	acc := b.node("cc")
	z := b.node("z")
	long := strings.Repeat("v", 200) + "end"
	b.put(0, 16, a)    // root.children = a
	b.put(a, 12, z)    // a.right = z (same length, greater)
	b.put(a, 16, ab)   // a.children = b
	b.put(ab, 12, acc) // b.right = cc (longer)
	b.put(ab, 4, b.info("a.b", "short", false))
	b.put(acc, 4, b.info("a.cc", long, true))
	zInfo := b.info("z", "new", false)
	b.put(z, 4, zInfo)

	m := mapped{b: b.data}
	for name, want := range map[string]string{"a.b": "short", "a.cc": long, "z": "new"} {
		info, ok := m.find(name)
		require.True(t, ok, name)
		require.Equal(t, want, m.value(info), name)
	}
	for _, name := range []string{"a", "a.d", "a.b.c", "y"} {
		_, ok := m.find(name)
		require.False(t, ok, name)
	}

	// A writer mid-update sets the dirty bit; readers use the backup copy.
	copy(b.data[areaHeaderSize+dirtyBackupOffset:], "old")
	b.put(zInfo, 0, 3<<24|serialDirty)
	require.Equal(t, "old", m.value(zInfo))

	props := m.appendAll(nil, 0)
	require.NoError(t, m.err)
	require.ElementsMatch(t, []Property{{"a.b", "short"}, {"a.cc", long}, {"z", "old"}}, props)
}

func TestAreaCorruptOffsetIsError(t *testing.T) {
	b := newAreaBuilder()
	b.put(0, 16, 1<<20) // root.children far out of range
	m := mapped{b: b.data}
	_, ok := m.find("a")
	require.False(t, ok)
	require.Error(t, m.err)
}
