// Package aconfig reads the build-time aconfig flag values of an Android image.
//
// It decodes /system/etc/aconfig_flags.pb, the serialized `parsed_flags`
// message from AOSP build/make/tools/aconfig/aconfig_protos/protos/aconfig.proto.
// Only plain file reads are used.
package aconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
)

// SystemFlagsPath is the system partition's parsed flag file.
//
// TODO: also read the system_ext, product, vendor and APEX containers' flag
// files; a flag declared only there reads as missing today.
const SystemFlagsPath = "/system/etc/aconfig_flags.pb"

// firstMandatorySDK is the first SDK whose images always ship every flag in
// aconfig_flags.pb; below it a missing flag or file predates aconfig gating.
const firstMandatorySDK = 36

// Field numbers and enum values from aconfig.proto (android16-release):
//
//	message parsed_flags { repeated parsed_flag parsed_flag = 1; }
//	message parsed_flag {
//	  optional string package = 1; optional string name = 2;
//	  optional flag_state state = 6; optional flag_permission permission = 7;
//	  optional bool is_fixed_read_only = 9; ... }
//	enum flag_state { ENABLED = 1; DISABLED = 2; }
//	enum flag_permission { READ_ONLY = 1; READ_WRITE = 2; }
const (
	fieldParsedFlag      = 1
	fieldPackage         = 1
	fieldName            = 2
	fieldState           = 6
	fieldPermission      = 7
	fieldIsFixedReadOnly = 9

	stateEnabled       = 1
	permissionReadOnly = 1
)

// Flag is one decoded `parsed_flag` entry.
type Flag struct {
	Package         string
	Name            string
	Enabled         bool
	ReadOnly        bool
	IsFixedReadOnly bool
}

// Flags is an immutable snapshot of an image's flag values.
//
// A nil *Flags stands for the process snapshot, as returned by System.
type Flags struct {
	byName map[string]Flag
	// unreadable is set when the flag file exists but could not be read.
	unreadable error
}

// AconfigFlag reports a fully qualified flag's value on an image of SDK sdk
// (0 when unknown).
//
//   - A READ_ONLY flag is known: its value cannot change at runtime.
//   - A READ_WRITE flag may change at runtime, so it is unknown.
//   - A missing flag (or missing file) is disabled below SDK 36, where it
//     predates the gate; from SDK 36, or with an unknown SDK, it is unknown,
//     since the gate may have been removed from the source after shipping.
//
// Example: enabled, known := flags.AconfigFlag("android.security.prevent_intent_redirect", 36).
func (f *Flags) AconfigFlag(name string, sdk int) (enabled, known bool) {
	if f == nil {
		f = System()
	}
	if f.unreadable != nil {
		return false, false
	}
	flag, ok := f.byName[name]
	if !ok {
		return false, sdk > 0 && sdk < firstMandatorySDK
	}
	if !flag.ReadOnly {
		return false, false
	}
	return flag.Enabled, true
}

// Lookup returns the decoded entry for a fully qualified flag name.
func (f *Flags) Lookup(name string) (Flag, bool) {
	if f == nil {
		f = System()
	}
	flag, ok := f.byName[name]
	return flag, ok
}

var systemFlags = sync.OnceValue(func() *Flags { return loadOrUnreadable(SystemFlagsPath) })

// System returns this process's snapshot of SystemFlagsPath, loaded on first use.
// A file that exists but cannot be read leaves every flag unknown.
//
// Example: enabled, known := aconfig.System().AconfigFlag(name, sdk).
func System() *Flags { return systemFlags() }

func loadOrUnreadable(path string) *Flags {
	flags, err := Load(path)
	if err != nil {
		return &Flags{unreadable: err}
	}
	return flags
}

// Load reads a flag file; a missing file yields an empty snapshot.
//
// Example: flags, err := aconfig.Load(aconfig.SystemFlagsPath).
func Load(path string) (*Flags, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Flags{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("aconfig: reading %s: %w", path, err)
	}
	flags, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("aconfig: %s: %w", path, err)
	}
	return flags, nil
}

// Parse decodes a serialized `parsed_flags` message.
func Parse(data []byte) (*Flags, error) {
	flags := &Flags{byName: make(map[string]Flag)}
	err := walkFields(data, func(num int, wireType int, varint uint64, bytes []byte) error {
		if num != fieldParsedFlag || wireType != wireBytes {
			return nil
		}
		flag, err := parseFlag(bytes)
		if err != nil {
			return err
		}
		flags.byName[flag.Package+"."+flag.Name] = flag
		return nil
	})
	if err != nil {
		return nil, err
	}
	return flags, nil
}

func parseFlag(data []byte) (Flag, error) {
	var flag Flag
	err := walkFields(data, func(num int, wireType int, varint uint64, bytes []byte) error {
		switch {
		case num == fieldPackage && wireType == wireBytes:
			flag.Package = string(bytes)
		case num == fieldName && wireType == wireBytes:
			flag.Name = string(bytes)
		case num == fieldState && wireType == wireVarint:
			flag.Enabled = varint == stateEnabled
		case num == fieldPermission && wireType == wireVarint:
			flag.ReadOnly = varint == permissionReadOnly
		case num == fieldIsFixedReadOnly && wireType == wireVarint:
			flag.IsFixedReadOnly = varint != 0
		}
		return nil
	})
	if err != nil {
		return Flag{}, fmt.Errorf("parsed_flag: %w", err)
	}
	if flag.Package == "" || flag.Name == "" {
		return Flag{}, fmt.Errorf("parsed_flag: missing package or name")
	}
	return flag, nil
}

// Protobuf wire types.
const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

// walkFields visits each field of one protobuf message.
func walkFields(data []byte, visit func(num int, wireType int, varint uint64, bytes []byte) error) error {
	for len(data) > 0 {
		key, n := readVarint(data)
		if n == 0 {
			return fmt.Errorf("truncated field key")
		}
		data = data[n:]
		num, wireType := int(key>>3), int(key&7)
		if num == 0 {
			return fmt.Errorf("invalid field number 0")
		}
		var (
			varint uint64
			bytes  []byte
		)
		switch wireType {
		case wireVarint:
			varint, n = readVarint(data)
			if n == 0 {
				return fmt.Errorf("field %d: truncated varint", num)
			}
			data = data[n:]
		case wireFixed64, wireFixed32:
			size := 8
			if wireType == wireFixed32 {
				size = 4
			}
			if len(data) < size {
				return fmt.Errorf("field %d: truncated fixed value", num)
			}
			data = data[size:]
		case wireBytes:
			length, n := readVarint(data)
			if n == 0 || length > uint64(len(data)-n) {
				return fmt.Errorf("field %d: truncated length-delimited value", num)
			}
			bytes = data[n : n+int(length)]
			data = data[n+int(length):]
		default:
			return fmt.Errorf("field %d: unsupported wire type %d", num, wireType)
		}
		if err := visit(num, wireType, varint, bytes); err != nil {
			return err
		}
	}
	return nil
}

// readVarint returns the value and its byte length, or zero length when malformed.
func readVarint(data []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(data) && i < 10; i++ {
		v |= uint64(data[i]&0x7f) << (7 * i)
		if data[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}
