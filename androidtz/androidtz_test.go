//go:build linux

package androidtz

import (
	"encoding/binary"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// buildBundle lays out a tzdata bundle holding the given TZif zones.
func buildBundle(zones map[string][]byte, order []string) []byte {
	index := make([]byte, 0, len(order)*indexEntrySize)
	var data []byte
	for _, name := range order {
		entry := make([]byte, indexEntrySize)
		copy(entry, name)
		binary.BigEndian.PutUint32(entry[indexNameSize:], uint32(len(data)))
		binary.BigEndian.PutUint32(entry[indexNameSize+4:], uint32(len(zones[name])))
		index = append(index, entry...)
		data = append(data, zones[name]...)
	}
	header := make([]byte, headerSize)
	copy(header, "tzdata2026a\x00")
	binary.BigEndian.PutUint32(header[indexOffsetPos:], headerSize)
	binary.BigEndian.PutUint32(header[dataOffsetPos:], uint32(headerSize+len(index)))
	binary.BigEndian.PutUint32(header[20:], uint32(headerSize+len(index)+len(data)))
	return append(append(header, index...), data...)
}

func TestLoadFromBundleAppliesDST(t *testing.T) {
	ny, err := os.ReadFile("/usr/share/zoneinfo/America/New_York")
	require.NoError(t, err, "host tzdata needed as TZif fixture")
	utc, err := os.ReadFile("/usr/share/zoneinfo/UTC")
	require.NoError(t, err)
	bundle := buildBundle(
		map[string][]byte{"America/New_York": ny, "UTC": utc},
		[]string{"America/New_York", "UTC"},
	)

	loc, err := loadFromBundle(bundle, "America/New_York")
	require.NoError(t, err)
	const layout = "2006-01-02T15:04:05-0700"
	require.Equal(t, "2026-07-01T08:00:00-0400", time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC).In(loc).Format(layout))
	require.Equal(t, "2026-01-01T07:00:00-0500", time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).In(loc).Format(layout))

	_, err = loadFromBundle(bundle, "Mars/Olympus")
	require.Error(t, err)
	_, err = loadFromBundle([]byte("garbage"), "UTC")
	require.Error(t, err)
}
