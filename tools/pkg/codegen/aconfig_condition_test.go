package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestJavaWireAconfigCondition compiles a generated Java-wire parcelable whose
// trailing int32 is gated on an aconfig flag and checks its bytes and errors:
// enabled writes and reads the tail, disabled/absent omits it, unknown errors.
//
// Example: Intent's creator-token marker behind prevent_intent_redirect.
func TestJavaWireAconfigCondition(t *testing.T) {
	t.Parallel()
	decl := &parser.ParcelableDecl{ParcName: "Holder", Fields: []*parser.FieldDecl{
		{FieldName: "Action", Type: &parser.TypeSpecifier{Name: "int"}},
		{FieldName: "Tail", Type: &parser.TypeSpecifier{Name: "int"}},
	}, JavaWireFormat: []parser.JavaWireField{
		{Name: "Action", WriteMethod: "int32"},
		{Name: "Tail", WriteMethod: "int32", Condition: "aconfig:android.security.prevent_intent_redirect"},
		{Name: "0", WriteMethod: "int32", Condition: "aconfig:android.security.prevent_intent_redirect"},
	}}
	src, err := GenerateParcelable(decl, "example", "example.Holder", WithCurrentPkg("example"))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "holder.go"), src, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "holder_test.go"), []byte(aconfigConditionWitness), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", filepath.Join(dir, "holder.go"), filepath.Join(dir, "holder_test.go"))
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s\n%s", output, src)
}

func TestAconfigConditionFlag(t *testing.T) {
	t.Parallel()
	flag, ok := aconfigConditionFlag("aconfig:android.security.prevent_intent_redirect")
	require.True(t, ok)
	require.Equal(t, "android.security.prevent_intent_redirect", flag)
	for _, cond := range []string{"", "aconfig:", "FieldsMask & 256", "_null_flag"} {
		_, ok := aconfigConditionFlag(cond)
		require.False(t, ok, cond)
	}
}

const aconfigConditionWitness = `package example

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

type flags map[string][2]bool

func (f flags) AconfigFlag(name string) (bool, bool) {
	v, ok := f[name]
	if !ok {
		return false, true
	}
	return v[0], v[1]
}

const flag = "android.security.prevent_intent_redirect"

func TestHolderAconfigWire(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		flags parcel.AconfigFlags
		tail  bool
	}{
		{"enabled", flags{flag: {true, true}}, true},
		{"disabled", flags{flag: {false, true}}, false},
		{"absent", flags{}, false},
	} {
		p := parcel.New()
		p.SetAconfigFlags(tc.flags)
		if err := (&Holder{Action: 7, Tail: 0}).MarshalParcel(ctx, p); err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		want := parcel.New()
		want.WriteInt32(7)
		if tc.tail {
			want.WriteInt32(0)
			want.WriteInt32(0)
		}
		if !bytes.Equal(p.Data(), want.Data()) {
			t.Fatalf("%s: wire %x, want %x", tc.name, p.Data(), want.Data())
		}

		in := parcel.New()
		in.WriteInt32(7)
		in.WriteInt32(9)
		in.WriteInt32(0)
		in.SetPosition(0)
		in.SetAconfigFlags(tc.flags)
		var got Holder
		if err := got.UnmarshalParcel(in); err != nil {
			t.Fatalf("%s: unmarshal: %v", tc.name, err)
		}
		wantTail, wantPos := int32(0), 4
		if tc.tail {
			wantTail, wantPos = 9, 12
		}
		if got.Tail != wantTail || in.Position() != wantPos {
			t.Fatalf("%s: tail %d at %d, want %d at %d", tc.name, got.Tail, in.Position(), wantTail, wantPos)
		}
	}

	nonZero := parcel.FromBytes([]byte{7, 0, 0, 0, 9, 0, 0, 0, 1, 0, 0, 0})
	nonZero.SetAconfigFlags(flags{flag: {true, true}})
	var got Holder
	if err := got.UnmarshalParcel(nonZero); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("non-zero gated literal: unmarshal error %v, want unsupported", err)
	}

	for _, unknown := range []parcel.AconfigFlags{nil, flags{flag: {true, false}}} {
		p := parcel.New()
		p.SetAconfigFlags(unknown)
		err := (&Holder{}).MarshalParcel(ctx, p)
		if err == nil || !strings.Contains(err.Error(), flag) {
			t.Fatalf("unknown %v: marshal error %v, want one naming %s", unknown, err, flag)
		}
		in := parcel.FromBytes([]byte{7, 0, 0, 0, 9, 0, 0, 0})
		in.SetAconfigFlags(unknown)
		var got Holder
		if err := got.UnmarshalParcel(in); err == nil || !strings.Contains(err.Error(), flag) {
			t.Fatalf("unknown %v: unmarshal error %v, want one naming %s", unknown, err, flag)
		}
	}
}
`
