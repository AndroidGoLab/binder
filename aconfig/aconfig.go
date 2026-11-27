// Package aconfig reads the build-time aconfig flag values of an Android image.
//
// It decodes every container's etc/aconfig_flags.pb, the serialized
// `parsed_flags` message from AOSP
// build/make/tools/aconfig/aconfig_protos/protos/aconfig.proto.
// Only plain file reads are used.
package aconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"path"

	"google.golang.org/protobuf/encoding/protowire"
)

// flagsFile is a container's parsed flag file, relative to the container root.
const flagsFile = "etc/aconfig_flags.pb"

// firstMandatorySDK is the first SDK whose images always ship every flag in
// aconfig_flags.pb; below it a missing flag or file predates aconfig gating.
const firstMandatorySDK = 36

// partitionContainers are the image partitions that ship a flag file; each
// APEX ships its own as apex/<name>/etc/aconfig_flags.pb.
//
// Example: LoadImage reads system/etc/aconfig_flags.pb first.
var partitionContainers = []string{"system", "system_ext", "product", "vendor"}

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
	fieldParsedFlag      protowire.Number = 1
	fieldPackage         protowire.Number = 1
	fieldName            protowire.Number = 2
	fieldState           protowire.Number = 6
	fieldPermission      protowire.Number = 7
	fieldIsFixedReadOnly protowire.Number = 9

	stateEnabled       = 1
	permissionReadOnly = 1
)

// Flag is one decoded `parsed_flag` entry.
//
// Example: Flag{Package: "android.security", Name: "prevent_intent_redirect", Enabled: true, ReadOnly: true}.
type Flag struct {
	Package         string
	Name            string
	Enabled         bool
	ReadOnly        bool
	IsFixedReadOnly bool
}

// Flags is an immutable snapshot of an image's flag values.
//
// Example: the result of LoadImage(os.DirFS("/")) on a device.
type Flags struct {
	byName map[string]Flag
}

// AconfigFlag reports a fully qualified flag's value on an image of SDK sdk
// (0 when unknown).
//
//   - A READ_ONLY flag is known: its value cannot change at runtime.
//   - A READ_WRITE flag may change at runtime, so it is unknown.
//   - A missing flag is disabled below SDK 36, where it predates the gate;
//     from SDK 36, or with an unknown SDK, it is unknown, since the gate may
//     have been removed from the source after shipping.
//
// Example: enabled, known := flags.AconfigFlag("android.security.prevent_intent_redirect", 36).
func (f *Flags) AconfigFlag(
	name string,
	sdk int,
) (enabled, known bool) {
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
//
// Example: flag, ok := flags.Lookup("android.security.prevent_intent_redirect").
func (f *Flags) Lookup(name string) (Flag, bool) {
	flag, ok := f.byName[name]
	return flag, ok
}

// LoadImage reads the union of the flag files of every container of the
// image rooted at root: system, system_ext, product, vendor and each APEX.
// A container without a flag file is skipped; any other read or parse
// error, or one flag declared with different values in two containers, is
// an error.
//
// Example: flags, err := aconfig.LoadImage(os.DirFS("/")).
func LoadImage(root fs.FS) (*Flags, error) {
	apexFiles, err := fs.Glob(root, path.Join("apex", "*", flagsFile))
	if err != nil {
		return nil, fmt.Errorf("aconfig: listing APEX flag files: %w", err)
	}
	files := make([]string, 0, len(partitionContainers)+len(apexFiles))
	for _, container := range partitionContainers {
		files = append(files, path.Join(container, flagsFile))
	}
	files = append(files, apexFiles...)

	image := &Flags{byName: make(map[string]Flag)}
	for _, file := range files {
		data, err := fs.ReadFile(root, file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("aconfig: reading %s: %w", file, err)
		}
		container, err := Parse(data)
		if err != nil {
			return nil, fmt.Errorf("aconfig: %s: %w", file, err)
		}
		if err := image.merge(container, file); err != nil {
			return nil, err
		}
	}
	return image, nil
}

// merge adds a container's flags. A flag already present must be identical:
// an APEX is mounted both as <name> and <name>@<version>.
//
// Example: image.merge(container, "system_ext/etc/aconfig_flags.pb").
func (f *Flags) merge(
	container *Flags,
	file string,
) error {
	for name, flag := range container.byName {
		prev, ok := f.byName[name]
		if ok && prev != flag {
			return fmt.Errorf("aconfig: %s declares %s as %+v, another container as %+v", file, name, flag, prev)
		}
		f.byName[name] = flag
	}
	return nil
}

// Parse decodes a serialized `parsed_flags` message.
//
// Example: flags, err := aconfig.Parse(data).
func Parse(data []byte) (*Flags, error) {
	flags := &Flags{byName: make(map[string]Flag)}
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			return nil, fmt.Errorf("parsed_flags: %w", protowire.ParseError(n))
		}
		data = data[n:]
		if num != fieldParsedFlag || typ != protowire.BytesType {
			n = protowire.ConsumeFieldValue(num, typ, data)
			if n < 0 {
				return nil, fmt.Errorf("parsed_flags field %d: %w", num, protowire.ParseError(n))
			}
			data = data[n:]
			continue
		}
		body, n := protowire.ConsumeBytes(data)
		if n < 0 {
			return nil, fmt.Errorf("parsed_flag: %w", protowire.ParseError(n))
		}
		data = data[n:]
		flag, err := parseFlag(body)
		if err != nil {
			return nil, err
		}
		flags.byName[flag.Package+"."+flag.Name] = flag
	}
	return flags, nil
}

// parseFlag decodes one `parsed_flag` message, skipping fields it does not model.
//
// Example: flag, err := parseFlag(body).
func parseFlag(data []byte) (Flag, error) {
	var flag Flag
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			return Flag{}, fmt.Errorf("parsed_flag: %w", protowire.ParseError(n))
		}
		data = data[n:]
		n = flag.consumeField(num, typ, data)
		if n < 0 {
			return Flag{}, fmt.Errorf("parsed_flag field %d: %w", num, protowire.ParseError(n))
		}
		data = data[n:]
	}
	if flag.Package == "" || flag.Name == "" {
		return Flag{}, fmt.Errorf("parsed_flag: missing package or name")
	}
	return flag, nil
}

// consumeField decodes one field value into the flag and returns its length,
// or a negative protowire error code.
//
// Example: n := flag.consumeField(fieldState, protowire.VarintType, data).
func (flag *Flag) consumeField(
	num protowire.Number,
	typ protowire.Type,
	data []byte,
) int {
	switch {
	case num == fieldPackage && typ == protowire.BytesType:
		v, n := protowire.ConsumeString(data)
		flag.Package = v
		return n
	case num == fieldName && typ == protowire.BytesType:
		v, n := protowire.ConsumeString(data)
		flag.Name = v
		return n
	case num == fieldState && typ == protowire.VarintType:
		v, n := protowire.ConsumeVarint(data)
		flag.Enabled = v == stateEnabled
		return n
	case num == fieldPermission && typ == protowire.VarintType:
		v, n := protowire.ConsumeVarint(data)
		flag.ReadOnly = v == permissionReadOnly
		return n
	case num == fieldIsFixedReadOnly && typ == protowire.VarintType:
		v, n := protowire.ConsumeVarint(data)
		flag.IsFixedReadOnly = protowire.DecodeBool(v)
		return n
	default:
		return protowire.ConsumeFieldValue(num, typ, data)
	}
}
