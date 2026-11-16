package resolver

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestDefinitionDocuments keeps file-specific import context for nested types.
//
// Example: two definitions in one package may import different Item types.
func TestDefinitionDocuments(t *testing.T) {
	t.Parallel()
	r := New(nil)
	r.SetSkipUnresolved(true)
	first := &parser.Document{
		Package: &parser.PackageDecl{Name: "example"},
		Imports: []*parser.ImportDecl{{Name: "first.Item"}},
		Definitions: []parser.Definition{&parser.ParcelableDecl{
			ParcName: "Outer",
			NestedTypes: []parser.Definition{&parser.ParcelableDecl{ParcName: "Inner"}},
		}},
	}
	second := &parser.Document{
		Package: &parser.PackageDecl{Name: "example"},
		Imports: []*parser.ImportDecl{{Name: "second.Item"}},
		Definitions: []parser.Definition{&parser.ParcelableDecl{ParcName: "Other"}},
	}
	require.NoError(t, r.ResolveDocument(first, "first.aidl"))
	require.NoError(t, r.ResolveDocument(second, "second.aidl"))
	require.Same(t, first, r.DefinitionDocuments["example.Outer"])
	require.Same(t, first, r.DefinitionDocuments["example.Outer.Inner"])
	require.Same(t, second, r.DefinitionDocuments["example.Other"])
	require.NotSame(t, r.DefinitionDocuments["example.Outer"], r.DefinitionDocuments["example.Other"])
}
