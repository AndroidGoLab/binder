// Package audiopolicy names audio device ports the way the platform's
// audio policy service renders them.
//
// The names come from the media.audio_policy dump (what `dumpsys
// media.audio_policy` prints), read over binder with binder.Dump. Each
// device descriptor appears as
//
//	Port ID: <id>; "<tag name>"; {<legacy type>, @:<address>}
//
// (frameworks/av DeviceDescriptorBase::dump and DeviceDescriptor::dump;
// the tag part is absent when the tag name is empty). This package
// depends on that text format: it is the same text users already match
// against, and it carries vendor device types the AOSP type table lacks.
// The parser fixtures in testdata catch format drift.
package audiopolicy

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"strconv"
)

// DumpDevice is one device descriptor line of the audio policy dump.
type DumpDevice struct {
	ID int32
	// TagName is the device's tagName from the audio policy
	// configuration; empty when the descriptor has none.
	TagName string
	// LegacyType is the platform's audio_devices_t name, vendor types
	// included (e.g. AUDIO_DEVICE_IN_2MIC).
	LegacyType string
	Address    string
}

// String renders d as the dump does after "Port ID: <id>; ".
func (d DumpDevice) String() string {
	typeAddr := fmt.Sprintf("{%s, @:%s}", d.LegacyType, d.Address)
	if d.TagName == "" {
		return typeAddr
	}
	return fmt.Sprintf("\"%s\"; %s", d.TagName, typeAddr)
}

// deviceLine matches a numbered or bare device descriptor line. Lines from
// other dump sections (mix ports, "[sink N] Device Port ID: ..." patches)
// have other prefixes or no "{type, @:address}" tail.
var deviceLine = regexp.MustCompile(`^\s*(?:\d+\.\s+)?Port ID: (\d+); (?:"(.*)"; )?\{([^,{}]+), @:(.*)\}$`)

// ParseDumpDevices returns the device descriptors in an audio policy dump,
// keyed by port ID. A port listed in several sections must render the same
// way each time.
func ParseDumpDevices(dump []byte) (map[int32]DumpDevice, error) {
	devices := map[int32]DumpDevice{}
	scanner := bufio.NewScanner(bytes.NewReader(dump))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		m := deviceLine.FindSubmatch(scanner.Bytes())
		if m == nil {
			continue
		}
		id, err := strconv.ParseInt(string(m[1]), 10, 32)
		if err != nil {
			return nil, fmt.Errorf("audiopolicy: port ID %q: %w", m[1], err)
		}
		d := DumpDevice{
			ID:         int32(id),
			TagName:    string(m[2]),
			LegacyType: string(m[3]),
			Address:    string(m[4]),
		}
		if prev, ok := devices[d.ID]; ok && prev != d {
			return nil, fmt.Errorf("audiopolicy: port %d dumped as both %s and %s", d.ID, prev, d)
		}
		devices[d.ID] = d
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("audiopolicy: scan dump: %w", err)
	}
	return devices, nil
}
