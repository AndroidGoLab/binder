package aconfig

import (
	"os"
	"path/filepath"
	"testing"
)

// pb encodes protobuf fields using aconfig.proto's field numbers.
type pb []byte

func (b pb) varint(v uint64) pb {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func (b pb) key(num, wireType int) pb { return b.varint(uint64(num<<3 | wireType)) }

func (b pb) uintField(num int, v uint64) pb { return b.key(num, wireVarint).varint(v) }

func (b pb) bytesField(num int, v []byte) pb {
	return append(b.key(num, wireBytes).varint(uint64(len(v))), v...)
}

// parsedFlag encodes a parsed_flag with the unread namespace, bug, trace and container fields too.
func parsedFlag(pkg, name string, state, permission uint64, fixed bool) []byte {
	trace := pb(nil).bytesField(1, []byte("src.aconfig")).uintField(2, state).uintField(3, permission)
	var fixedValue uint64
	if fixed {
		fixedValue = 1
	}
	return pb(nil).
		bytesField(1, []byte(pkg)).
		bytesField(2, []byte(name)).
		bytesField(3, []byte("ns")).
		bytesField(5, []byte("b/1")).
		uintField(6, state).
		uintField(7, permission).
		bytesField(8, trace).
		uintField(9, fixedValue).
		uintField(10, 1).
		bytesField(11, []byte("system"))
}

func fixture() []byte {
	return pb(nil).
		bytesField(1, parsedFlag("android.security", "prevent_intent_redirect", 1, 1, true)).
		bytesField(1, parsedFlag("android.app", "modes_api", 1, 1, false)).
		bytesField(1, parsedFlag("android.app", "disabled_ro", 2, 1, true)).
		bytesField(1, parsedFlag("android.app", "enabled_rw", 1, 2, false))
}

func TestParseFixture(t *testing.T) {
	flags, err := Parse(fixture())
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
		// Declared in system_ext and an APEX, not in /system: unknown, not disabled.
		{"com.android.launcher3.all_apps_blur", 36, false, false},
		{"com.android.bluetooth.flags.a2dp_delay_report_in_dumpsys", 37, false, false},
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

// TestSystemLoadsOnce checks the process snapshot is built once and that a
// nil *Flags answers from it, like an absent override.
func TestSystemLoadsOnce(t *testing.T) {
	first := System()
	if first == nil || System() != first {
		t.Fatal("System() must return one cached snapshot")
	}
	const name = "android.security.prevent_intent_redirect"
	var typedNil *Flags
	for _, sdk := range []int{35, 36} {
		e1, k1 := typedNil.AconfigFlag(name, sdk)
		e2, k2 := first.AconfigFlag(name, sdk)
		if e1 != e2 || k1 != k2 {
			t.Errorf("sdk %d: nil (%v, %v) != System (%v, %v)", sdk, e1, k1, e2, k2)
		}
	}
}

func TestParseRejectsTruncated(t *testing.T) {
	data := fixture()
	if _, err := Parse(data[:len(data)-3]); err == nil {
		t.Fatal("truncated fixture parsed without error")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	missing, err := Load(filepath.Join(dir, "absent.pb"))
	if err != nil {
		t.Fatal(err)
	}
	for sdk, wantKnown := range map[int]bool{35: true, 36: false} {
		if enabled, known := missing.AconfigFlag("android.security.prevent_intent_redirect", sdk); enabled || known != wantKnown {
			t.Errorf("missing file flag at SDK %d = (%v, %v), want (false, %v)", sdk, enabled, known, wantKnown)
		}
	}
	if enabled, known := loadOrUnreadable(dir).AconfigFlag("android.security.prevent_intent_redirect", 35); enabled || known {
		t.Errorf("unreadable file flag = (%v, %v), want unknown", enabled, known)
	}
	path := filepath.Join(dir, "aconfig_flags.pb")
	if err := os.WriteFile(path, fixture(), 0o600); err != nil {
		t.Fatal(err)
	}
	flags, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if enabled, known := flags.AconfigFlag("android.security.prevent_intent_redirect", 36); !enabled || !known {
		t.Errorf("loaded flag = (%v, %v), want enabled and known", enabled, known)
	}
}
