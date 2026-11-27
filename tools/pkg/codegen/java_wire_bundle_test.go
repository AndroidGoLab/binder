package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/stretchr/testify/require"
)

// TestJavaWireBundleAndNullMarker compiles a generated Java-wire parcelable
// and checks two wire rules against hand-built bytes:
//   - an unconditional writeBundle entry is a *Bundle field (nil is -1);
//   - an unmodeled delegate behind a "1"/0 presence marker writes 0 when null.
//
// Example: Intent's mExtras and mSourceBounds.
func TestJavaWireBundleAndNullMarker(t *testing.T) {
	t.Parallel()
	decl := &parser.ParcelableDecl{ParcName: "Holder", Fields: []*parser.FieldDecl{
		{FieldName: "Action", Type: &parser.TypeSpecifier{Name: "String"}},
		{FieldName: "Hint", Type: &parser.TypeSpecifier{Name: "int"}},
	}, JavaWireFormat: []parser.JavaWireField{
		{Name: "Action", WriteMethod: "string8"},
		{Name: "Extras", WriteMethod: "bundle"},
		{Name: "Hint", WriteMethod: "int32"},
		{Name: "SourceBounds", WriteMethod: "delegate", Condition: "_null_flag"},
	}}
	registry := resolver.NewTypeRegistry()
	registry.RegisterInPackage("android.os.Bundle", "android.os", &parser.ParcelableDecl{ParcName: "Bundle", NativeParcelable: true})
	src, err := GenerateParcelable(decl, "example", "example.Holder", WithRegistry(registry), WithCurrentPkg("example"))
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "holder.go"), src, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "holder_test.go"), []byte(javaWireBundleWitness), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", filepath.Join(dir, "holder.go"), filepath.Join(dir, "holder_test.go"))
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s\n%s", output, src)
}

const javaWireBundleWitness = `package example

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/android/os/types"
	"github.com/AndroidGoLab/binder/parcel"
)

func TestHolderWire(t *testing.T) {
	ctx := context.Background()
	extras := &types.Bundle{}
	x := "x"
	extras.Put("k", parcel.StringArrayValue{&x})
	for _, tc := range []struct {
		name   string
		extras *types.Bundle
		bundle func(*parcel.Parcel)
	}{
		{"null", nil, func(p *parcel.Parcel) { p.WriteInt32(-1) }},
		{"strings", extras, func(p *parcel.Parcel) {
			// BaseBundle.writeToParcelInner: length, 'BNDL', count, then
			// String16 key + Parcel.writeValue (VAL_STRINGARRAY 14).
			lengthPos := p.Len()
			p.WriteInt32(0)
			p.WriteInt32(0x4C444E42)
			start := p.Len()
			p.WriteInt32(1)
			p.WriteString16("k")
			p.WriteInt32(14)
			p.WriteInt32(1)
			p.WriteString16("x")
			binary.LittleEndian.PutUint32(p.Data()[lengthPos:], uint32(p.Len()-start))
		}},
	} {
		want := parcel.New()
		want.WriteString("a")
		tc.bundle(want)
		want.WriteInt32(7)
		want.WriteInt32(0) // null SourceBounds: the marker's else branch
		got := parcel.New()
		h := Holder{Action: "a", Extras: tc.extras, Hint: 7}
		if err := h.MarshalParcel(ctx, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Data(), want.Data()) {
			t.Fatalf("%s:\n got %x\nwant %x", tc.name, got.Data(), want.Data())
		}
		want.SetPosition(0)
		var back Holder
		if err := back.UnmarshalParcel(want); err != nil {
			t.Fatal(err)
		}
		if back.Action != "a" || back.Hint != 7 || (tc.extras == nil) != (back.Extras == nil) {
			t.Fatalf("%s: decoded %+v", tc.name, back)
		}
		if tc.extras != nil {
			if v, _ := back.Extras.Get("k"); len(v.(parcel.StringArrayValue)) != 1 || *v.(parcel.StringArrayValue)[0] != "x" {
				t.Fatalf("%s: extras k = %#v", tc.name, v)
			}
		}
	}
}
`
