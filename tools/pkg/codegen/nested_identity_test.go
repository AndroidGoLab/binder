package codegen

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	aidlparser "github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/stretchr/testify/require"
)

// TestGenerateAllNestedDefinitionUsesOwningPackage preserves nested ownership.
//
// Example: Vendor.Pkg.outer.Inner generates OuterInner in Vendor/Pkg.
func TestGenerateAllNestedDefinitionUsesOwningPackage(t *testing.T) {
	t.Parallel()
	doc, err := aidlparser.Parse("outer.aidl", []byte(`package Vendor.Pkg; parcelable outer { parcelable Inner { int value; } }`))
	require.NoError(t, err)
	r := resolver.New(nil)
	require.NoError(t, r.ResolveDocument(doc, "outer.aidl"))
	root := t.TempDir()
	require.NoError(t, NewGenerator(r, root).GenerateAll())
	file := filepath.Join(root, "Vendor", "Pkg", AIDLToGoFileName("outer.Inner"))
	generated, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	require.NoError(t, err)
	require.Equal(t, "Pkg", generated.Name.Name)
}

// TestGenerateFileRejectsAmbiguousImports checks direct generation preflight.
//
// Example: conflicting Item imports fail before any output is generated.
func TestGenerateFileRejectsAmbiguousImports(t *testing.T) {
	t.Parallel()
	doc, err := aidlparser.Parse("client.aidl", []byte(`package client; import first.Item; import second.Item; interface ITest { void send(in Item value); }`))
	require.NoError(t, err)
	r := resolver.New(nil)
	r.SetSkipUnresolved(true)
	err = NewGenerator(r, t.TempDir()).GenerateFile(doc)
	require.ErrorContains(t, err, "conflicting imports")
}

// TestWindowConfigurationStandaloneAndAggregateOwnership tests the two generation plans.
//
// Example: a standalone codec runs from its generated file without an installed shared body.
func TestWindowConfigurationStandaloneAndAggregateOwnership(t *testing.T) {
	t.Parallel()
	doc, err := aidlparser.Parse("WindowConfiguration.aidl", []byte("package android.app; parcelable WindowConfiguration;"))
	require.NoError(t, err)
	decl := doc.Definitions[0].(*aidlparser.ParcelableDecl)
	decl.Fields = []*aidlparser.FieldDecl{{FieldName: "State", Type: &aidlparser.TypeSpecifier{Name: "int"}}}
	decl.JavaWireFormat = []aidlparser.JavaWireField{{Name: "State", WriteMethod: "int32"}}
	r := resolver.New(nil)
	root := t.TempDir()
	g := NewGenerator(r, root)
	require.NoError(t, g.GenerateFile(doc))
	pkg := filepath.Join(root, "android", "app")
	body := filepath.Join(pkg, "windowconfiguration.go")
	test := filepath.Join(pkg, "body_test.go")
	require.NoError(t, os.WriteFile(test, []byte(`package app
import ("testing"; "github.com/AndroidGoLab/binder/parcel")
// TestLocalBody runs the standalone codec.
//
// Example: State is written as one scalar.
func TestLocalBody(t *testing.T) {
	t.Parallel()
	p := parcel.New()
	v := WindowConfiguration{State: 42}
	if err := v.MarshalParcel(t.Context(),p); err != nil || p.Len() != 4 {
		t.Fatalf("marshal: %v (%d bytes)",err,p.Len())
	}
}
`), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", body, test)
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)

	require.NoError(t, g.GenerateAll())
	require.FileExists(t, filepath.Join(root, windowConfigurationGoPackage, "windowconfiguration.go"))
	require.FileExists(t, filepath.Join(pkg, "types", "windowconfiguration.go"))
}
