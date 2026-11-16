package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestConvertTypeRefPreservesBindings verifies recursive identity projection.
//
// Example: List<Item[]> retains the imported Item identity and source spelling.
func TestConvertTypeRefPreservesBindings(t *testing.T) {
	t.Parallel()
	binding := &parser.TypeBinding{Canonical: "first.Outer.Item", Package: "first", Type: "Outer.Item"}
	input := &parser.TypeSpecifier{Name: "List", Binding: &parser.TypeBinding{Canonical: "List"}, TypeArgs: []*parser.TypeSpecifier{{Name: "Item", Binding: binding, IsArray: true}}}
	ref := convertTypeRef(input)
	require.Equal(t, "List", ref.Name)
	require.Equal(t, "List", ref.Binding.Canonical)
	require.Equal(t, "Item", ref.TypeArgs[0].Name)
	require.Equal(t, binding, ref.TypeArgs[0].Binding)
	require.True(t, ref.TypeArgs[0].IsArray)
}

// TestRunExplicitFilesRejectsAmbiguousImports reports competing identities.
//
// Example: two imports named Item cannot be resolved by registration order.
func TestRunExplicitFilesRejectsAmbiguousImports(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "ITest.aidl")
	require.NoError(t, os.WriteFile(path, []byte(`package client; import first.Item; import second.Item; interface ITest { void send(in Item value); }`), 0o600))
	err := runExplicitFiles(filepath.Join(root, "specs"), []string{root}, []string{path}, typeCorrectionInput{})
	require.ErrorContains(t, err, "conflicting imports")
}

// TestFileDescriptorBindingSurvivesSpecRoundTrip retains the raw-FD token.
//
// Example: an unimported FileDescriptor remains a builtin after YAML encoding.
func TestFileDescriptorBindingSurvivesSpecRoundTrip(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "ITest.aidl")
	require.NoError(t, os.WriteFile(path, []byte(`package client; interface ITest { void send(in FileDescriptor fd); }`), 0o600))
	require.NoError(t, runExplicitFiles(filepath.Join(root, "specs"), []string{root}, []string{path}, typeCorrectionInput{}))
	pkg, err := spec.ReadPackageSpec(filepath.Join(root, "specs", "client", "spec.yaml"))
	require.NoError(t, err)
	ref := pkg.Interfaces[0].Methods[0].Params[0].Type
	require.Equal(t, "FileDescriptor", ref.Name)
	require.Equal(t, "FileDescriptor", ref.Binding.Canonical)
}

// TestCorrectionSelectorsRequireTheirCorpus prevents silently ignored selections.
//
// Example: a baseline selector without a baseline corpus is an error.
func TestCorrectionSelectorsRequireTheirCorpus(t *testing.T) {
	t.Parallel()
	err := run("source", "output", false, 36, "", 35, nil, nil, typeCorrectionInput{
		Corrections: &resolver.TypeCorrections{},
		Version: "current",
		BaselineVersion: "api35",
	})
	require.ErrorContains(t, err, "baseline")
}
