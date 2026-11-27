package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestJavaWireFeatureCondition compiles a generated Java-wire parcelable with
// a dexfield-gated field and an aconfig-gated tail and checks its bytes and
// errors: an enabled feature writes and reads its field, a disabled one
// omits it, and an unknown one errors on marshal and unmarshal.
//
// Example: Intent's mExtendedFlags and its creator-token marker.
func TestJavaWireFeatureCondition(t *testing.T) {
	t.Parallel()
	decl := &parser.ParcelableDecl{ParcName: "Holder", Fields: []*parser.FieldDecl{
		{FieldName: "Action", Type: &parser.TypeSpecifier{Name: "int"}},
		{FieldName: "Ext", Type: &parser.TypeSpecifier{Name: "int"}},
		{FieldName: "Tail", Type: &parser.TypeSpecifier{Name: "int"}},
	}, JavaWireFormat: []parser.JavaWireField{
		{Name: "Action", WriteMethod: "int32"},
		{Name: "Ext", WriteMethod: "int32", Condition: "dexfield:android.content.Intent.mExtendedFlags"},
		{Name: "Tail", WriteMethod: "int32", Condition: "aconfig:android.security.prevent_intent_redirect"},
		{Name: "0", WriteMethod: "int32", Condition: "aconfig:android.security.prevent_intent_redirect"},
	}}
	src, err := GenerateParcelable(decl, "example", "example.Holder", WithCurrentPkg("example"))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "holder.go"), src, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "holder_test.go"), []byte(featureConditionWitness), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", filepath.Join(dir, "holder.go"), filepath.Join(dir, "holder_test.go"))
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s\n%s", output, src)
}

func TestIsWireFeatureCondition(t *testing.T) {
	t.Parallel()
	for _, cond := range []string{"aconfig:android.security.prevent_intent_redirect", "dexfield:android.content.Intent.mExtendedFlags"} {
		require.True(t, IsWireFeatureCondition(cond), cond)
	}
	for _, cond := range []string{"", "aconfig:", "dexfield:", "FieldsMask & 256", "_null_flag", "Flags.modesApi()"} {
		require.False(t, IsWireFeatureCondition(cond), cond)
	}
}

const featureConditionWitness = `package example

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

// features pins answers: value[0] enabled, value[1] known; absent is unknown.
type features map[string][2]bool

func (f features) Feature(name string) (bool, bool) {
	v, ok := f[name]
	return v[0], ok && v[1]
}

const (
	ext  = "dexfield:android.content.Intent.mExtendedFlags"
	tail = "aconfig:android.security.prevent_intent_redirect"
)

func words(v ...int32) []byte {
	p := parcel.New()
	for _, w := range v {
		p.WriteInt32(w)
	}
	return p.Data()
}

func TestHolderFeatureWire(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		features  features
		wire      []int32
		wantExt   int32
		wantTail  int32
	}{
		{"both", features{ext: {true, true}, tail: {true, true}}, []int32{7, 5, 9, 0}, 5, 9},
		{"ext only", features{ext: {true, true}, tail: {false, true}}, []int32{7, 5}, 5, 0},
		{"tail only", features{ext: {false, true}, tail: {true, true}}, []int32{7, 9, 0}, 0, 9},
		{"neither", features{ext: {false, true}, tail: {false, true}}, []int32{7}, 0, 0},
	} {
		p := parcel.New()
		p.SetWireFeatures(tc.features)
		if err := (&Holder{Action: 7, Ext: 5, Tail: 9}).MarshalParcel(ctx, p); err != nil {
			t.Fatalf("%s: marshal: %v", tc.name, err)
		}
		if want := words(tc.wire...); !bytes.Equal(p.Data(), want) {
			t.Fatalf("%s: wire %x, want %x", tc.name, p.Data(), want)
		}

		in := parcel.FromBytes(append(words(tc.wire...), words(42)...))
		in.SetWireFeatures(tc.features)
		var got Holder
		if err := got.UnmarshalParcel(in); err != nil {
			t.Fatalf("%s: unmarshal: %v", tc.name, err)
		}
		if got.Ext != tc.wantExt || got.Tail != tc.wantTail || in.Position() != 4*len(tc.wire) {
			t.Fatalf("%s: got ext=%d tail=%d at %d, want ext=%d tail=%d at %d", tc.name, got.Ext, got.Tail, in.Position(), tc.wantExt, tc.wantTail, 4*len(tc.wire))
		}
	}

	nonZero := parcel.FromBytes(words(7, 5, 9, 1))
	nonZero.SetWireFeatures(features{ext: {true, true}, tail: {true, true}})
	var got Holder
	if err := got.UnmarshalParcel(nonZero); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("non-zero gated literal: unmarshal error %v, want unsupported", err)
	}

	for _, tc := range []struct {
		features features
		unknown  string
	}{
		{features{tail: {true, true}}, ext},
		{features{ext: {true, false}, tail: {true, true}}, ext},
		{features{ext: {true, true}}, tail},
		{features{ext: {false, true}, tail: {true, false}}, tail},
	} {
		p := parcel.New()
		p.SetWireFeatures(tc.features)
		if err := (&Holder{}).MarshalParcel(ctx, p); err == nil || !strings.Contains(err.Error(), tc.unknown) {
			t.Fatalf("%v: marshal error %v, want one naming %s", tc.features, err, tc.unknown)
		}
		in := parcel.FromBytes(words(7, 5, 9, 0))
		in.SetWireFeatures(tc.features)
		var got Holder
		if err := got.UnmarshalParcel(in); err == nil || !strings.Contains(err.Error(), tc.unknown) {
			t.Fatalf("%v: unmarshal error %v, want one naming %s", tc.features, err, tc.unknown)
		}
	}

	// No override: this host's process snapshot has neither a framework.jar
	// nor a flag file, so both features are unknown at SDK 36.
	p := parcel.New()
	p.SetTargetAPILevel(36)
	if err := (&Holder{}).MarshalParcel(ctx, p); err == nil || !strings.Contains(err.Error(), "wire feature") {
		t.Fatalf("host snapshot: marshal error %v, want unknown feature", err)
	}
}
`
