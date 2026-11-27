//go:build linux

// Package androidtz loads time zones from the device's own tzdata bundle,
// the way bionic's localtime does, so pure-Go binaries (which find no
// /usr/share/zoneinfo or /etc/localtime on Android) format local time
// exactly like `date`.
//
// The bundle (libcore ZoneInfoDb, bionic tzcode/bionic.cpp) is a 24-byte
// header ("tzdata2024a\0", then big-endian index, data and final offsets),
// an index of 52-byte entries (name[40], start, length, raw GMT offset),
// and the concatenated TZif data the entries point into.
package androidtz

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/AndroidGoLab/binder/sysprop"
)

const (
	headerSize       = 24
	headerMagic      = "tzdata"
	indexOffsetPos   = 12
	dataOffsetPos    = 16
	indexEntrySize   = 52
	indexNameSize    = 40
	timezoneProperty = "persist.sys.timezone"
	defaultZone      = "GMT"
)

// bundlePaths lists the tzdata bundles in bionic's lookup order: the
// updatable APEX first, then the system image copy.
var bundlePaths = []string{
	"/apex/com.android.tzdata/etc/tz/tzdata",
	"/system/usr/share/zoneinfo/tzdata",
}

// Local returns the device's local time zone as bionic's tzset resolves
// it: $TZ when set, else the persist.sys.timezone property, else GMT.
//
// Example: loc, err := androidtz.Local(); time.Now().In(loc).
func Local() (*time.Location, error) {
	name, err := localName()
	if err != nil {
		return nil, err
	}
	return LoadLocation(name)
}

// localName returns the zone name Local loads.
func localName() (_ string, _err error) {
	if tz := os.Getenv("TZ"); tz != "" {
		return tz, nil
	}
	props, err := sysprop.Open()
	if err != nil {
		return "", fmt.Errorf("opening system properties: %w", err)
	}
	defer func() { _err = errors.Join(_err, props.Close()) }()

	name, err := props.Get(timezoneProperty)
	switch {
	case err == nil && name != "":
		return name, nil
	case err == nil, errors.Is(err, sysprop.ErrNotFound):
		return defaultZone, nil
	default:
		return "", fmt.Errorf("reading %s: %w", timezoneProperty, err)
	}
}

// LoadLocation loads the named zone from the first tzdata bundle present.
//
// Example: loc, err := androidtz.LoadLocation("Europe/Dublin").
func LoadLocation(name string) (*time.Location, error) {
	for _, path := range bundlePaths {
		bundle, err := os.ReadFile(path)
		switch {
		case err == nil:
			return loadFromBundle(bundle, name)
		case errors.Is(err, os.ErrNotExist):
			continue
		default:
			return nil, err
		}
	}
	return nil, fmt.Errorf("no tzdata bundle in %v", bundlePaths)
}

// loadFromBundle finds the named zone in a tzdata bundle.
func loadFromBundle(
	bundle []byte,
	name string,
) (*time.Location, error) {
	if len(bundle) < headerSize || !bytes.HasPrefix(bundle, []byte(headerMagic)) {
		return nil, errors.New("not a tzdata bundle")
	}
	be := binary.BigEndian
	index, data := uint64(be.Uint32(bundle[indexOffsetPos:])), uint64(be.Uint32(bundle[dataOffsetPos:]))
	if index > data || data > uint64(len(bundle)) {
		return nil, fmt.Errorf("tzdata bundle offsets out of range: index %d, data %d, size %d", index, data, len(bundle))
	}
	for e := index; e+indexEntrySize <= data; e += indexEntrySize {
		entry := bundle[e : e+indexEntrySize]
		if string(bytes.TrimRight(entry[:indexNameSize], "\x00")) != name {
			continue
		}
		start := data + uint64(be.Uint32(entry[indexNameSize:]))
		end := start + uint64(be.Uint32(entry[indexNameSize+4:]))
		if end > uint64(len(bundle)) {
			return nil, fmt.Errorf("tzdata entry %q out of range", name)
		}
		return time.LoadLocationFromTZData(name, bundle[start:end])
	}
	return nil, fmt.Errorf("time zone %q not in tzdata bundle", name)
}
