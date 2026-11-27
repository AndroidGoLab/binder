package aconfig

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"google.golang.org/protobuf/encoding/protowire"
)

// Field values from aconfig.proto.
const (
	enabled   = 1
	disabled  = 2
	readOnly  = 1
	readWrite = 2
)

// parsedFlag encodes a parsed_flag, including fields the reader skips
// (namespace, bug, trace, is_exported, container).
func parsedFlag(pkg, name string, state, permission uint64, fixed bool) []byte {
	var trace []byte
	trace = protowire.AppendTag(trace, 1, protowire.BytesType)
	trace = protowire.AppendString(trace, "src.aconfig")
	trace = protowire.AppendTag(trace, 2, protowire.VarintType)
	trace = protowire.AppendVarint(trace, state)

	var b []byte
	for _, f := range []struct {
		num protowire.Number
		s   string
	}{{1, pkg}, {2, name}, {3, "ns"}, {5, "b/1"}} {
		b = protowire.AppendTag(b, f.num, protowire.BytesType)
		b = protowire.AppendString(b, f.s)
	}
	b = protowire.AppendTag(b, 6, protowire.VarintType)
	b = protowire.AppendVarint(b, state)
	b = protowire.AppendTag(b, 7, protowire.VarintType)
	b = protowire.AppendVarint(b, permission)
	b = protowire.AppendTag(b, 8, protowire.BytesType)
	b = protowire.AppendBytes(b, trace)
	b = protowire.AppendTag(b, 9, protowire.VarintType)
	b = protowire.AppendVarint(b, protowire.EncodeBool(fixed))
	b = protowire.AppendTag(b, 11, protowire.BytesType)
	b = protowire.AppendString(b, "system")
	return b
}

// flagsFile encodes a parsed_flags message holding the given parsed_flag bodies.
func flagsFileOf(flags ...[]byte) []byte {
	var b []byte
	for _, f := range flags {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendBytes(b, f)
	}
	return b
}

func systemFixture() []byte {
	return flagsFileOf(
		parsedFlag("android.security", "prevent_intent_redirect", enabled, readOnly, true),
		parsedFlag("android.app", "modes_api", enabled, readOnly, false),
		parsedFlag("android.app", "disabled_ro", disabled, readOnly, true),
		parsedFlag("android.app", "enabled_rw", enabled, readWrite, false),
	)
}

func TestParseFixture(t *testing.T) {
	flags, err := Parse(systemFixture())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		sdk            int
		enabled, known bool
	}{
		{"android.security.prevent_intent_redirect", 36, true, true},
		{"android.app.modes_api", 36, true, true}, // READ_ONLY but not is_fixed_read_only
		{"android.app.disabled_ro", 36, false, true},
		{"android.app.enabled_rw", 36, false, false},
		{"android.app.absent", 35, false, true},
		{"android.app.absent", 36, false, false},
		{"android.app.absent", 0, false, false},
	} {
		enabled, known := flags.AconfigFlag(tc.name, tc.sdk)
		if enabled != tc.enabled || known != tc.known {
			t.Errorf("%s@%d = (%v, %v), want (%v, %v)", tc.name, tc.sdk, enabled, known, tc.enabled, tc.known)
		}
	}
	got, ok := flags.Lookup("android.app.enabled_rw")
	want := Flag{Package: "android.app", Name: "enabled_rw", Enabled: true}
	if !ok || got != want {
		t.Errorf("Lookup(enabled_rw) = %+v, %v; want %+v", got, ok, want)
	}
}

func TestParseRejectsTruncated(t *testing.T) {
	data := systemFixture()
	if _, err := Parse(data[:len(data)-3]); err == nil {
		t.Fatal("truncated fixture parsed without error")
	}
}

// TestLoadImage checks the union over system, system_ext, product, vendor and
// APEX flag files, that absent containers are skipped, and that other read
// errors, parse errors and conflicting duplicates fail.
func TestLoadImage(t *testing.T) {
	blur := flagsFileOf(parsedFlag("com.android.launcher3", "all_apps_blur", enabled, readOnly, false))
	bt := flagsFileOf(parsedFlag("com.android.bluetooth.flags", "a2dp_delay_report_in_dumpsys", enabled, readOnly, true))
	image := fstest.MapFS{
		"system/etc/aconfig_flags.pb":                           {Data: systemFixture()},
		"system_ext/etc/aconfig_flags.pb":                       {Data: blur},
		"apex/com.android.btservices/etc/aconfig_flags.pb":      {Data: bt},
		"apex/com.android.btservices@3501/etc/aconfig_flags.pb": {Data: bt}, // same APEX, versioned mount
	}
	flags, err := LoadImage(image)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"android.security.prevent_intent_redirect",
		"com.android.launcher3.all_apps_blur",
		"com.android.bluetooth.flags.a2dp_delay_report_in_dumpsys",
	} {
		if enabled, known := flags.AconfigFlag(name, 36); !enabled || !known {
			t.Errorf("%s = (%v, %v), want enabled and known", name, enabled, known)
		}
	}

	empty, err := LoadImage(fstest.MapFS{})
	if err != nil {
		t.Fatal(err)
	}
	for sdk, wantKnown := range map[int]bool{35: true, 36: false} {
		if enabled, known := empty.AconfigFlag("android.security.prevent_intent_redirect", sdk); enabled || known != wantKnown {
			t.Errorf("no flag files at SDK %d = (%v, %v), want (false, %v)", sdk, enabled, known, wantKnown)
		}
	}

	conflict := fstest.MapFS{
		"system/etc/aconfig_flags.pb": {Data: systemFixture()},
		"vendor/etc/aconfig_flags.pb": {Data: flagsFileOf(parsedFlag("android.security", "prevent_intent_redirect", disabled, readOnly, true))},
	}
	if _, err := LoadImage(conflict); err == nil || !strings.Contains(err.Error(), "android.security.prevent_intent_redirect") {
		t.Errorf("conflicting duplicate: err %v, want one naming the flag", err)
	}

	unreadable := fstest.MapFS{"product/etc/aconfig_flags.pb/oops": {Data: nil}} // a directory, not a file
	if _, err := LoadImage(unreadable); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("unreadable container: err %v, want a non-ENOENT error", err)
	}

	corrupt := fstest.MapFS{"system/etc/aconfig_flags.pb": {Data: []byte{0x0a, 0x05, 0x01}}}
	if _, err := LoadImage(corrupt); err == nil {
		t.Error("corrupt flag file loaded without error")
	}
}
