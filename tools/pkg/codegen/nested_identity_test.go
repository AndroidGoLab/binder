package codegen

import (
	"go/parser"
	"go/token"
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
