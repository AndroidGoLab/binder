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
		enabled, known bool
	}{
		{"android.security.prevent_intent_redirect", true, true},
		{"android.app.disabled_ro", false, true},
		{"android.app.enabled_rw", false, false},
		{"android.app.absent", false, true},
	} {
		enabled, known := flags.AconfigFlag(tc.name)
		if enabled != tc.enabled || known != tc.known {
			t.Errorf("%s = (%v, %v), want (%v, %v)", tc.name, enabled, known, tc.enabled, tc.known)
		}
	}
	got, ok := flags.Lookup("android.app.enabled_rw")
	want := Flag{Package: "android.app", Name: "enabled_rw", Enabled: true}
	if !ok || got != want {
		t.Errorf("Lookup(enabled_rw) = %+v, %v; want %+v", got, ok, want)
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
	if enabled, known := missing.AconfigFlag("android.security.prevent_intent_redirect"); enabled || !known {
		t.Errorf("missing file flag = (%v, %v), want disabled and known", enabled, known)
	}
	path := filepath.Join(dir, "aconfig_flags.pb")
	if err := os.WriteFile(path, fixture(), 0o600); err != nil {
		t.Fatal(err)
	}
	flags, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if enabled, known := flags.AconfigFlag("android.security.prevent_intent_redirect"); !enabled || !known {
		t.Errorf("loaded flag = (%v, %v), want enabled and known", enabled, known)
	}
}
