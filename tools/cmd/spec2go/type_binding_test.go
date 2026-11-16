package main

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/stretchr/testify/require"
)

// TestConvertTypeRefToASTPreservesBinding keeps source identity across spec loading.
//
// Example: a nested generic array keeps its exact imported target.
func TestConvertTypeRefToASTPreservesBinding(t *testing.T) {
	t.Parallel()
	binding := &parser.TypeBinding{Canonical: "first.Outer.Item", Package: "first", Type: "Outer.Item"}
	ref := spec.TypeRef{Name: "List", Binding: &parser.TypeBinding{Canonical: "List"}, TypeArgs: []spec.TypeRef{{Name: "Item", Binding: binding, IsArray: true}}}
	got := convertTypeRefToAST(ref)
	require.Equal(t, "List", got.Binding.Canonical)
	require.Equal(t, "Item", got.TypeArgs[0].Name)
	require.Equal(t, binding, got.TypeArgs[0].Binding)
	require.True(t, got.TypeArgs[0].IsArray)
}

// TestRawFileDescriptorBindingRestoresAST keeps the raw descriptor identity.
//
// Example: YAML FileDescriptor becomes the builtin, not ParcelFileDescriptor.
func TestRawFileDescriptorBindingRestoresAST(t *testing.T) {
	t.Parallel()
	ref := spec.TypeRef{Name: "FileDescriptor", Binding: &parser.TypeBinding{Canonical: "FileDescriptor"}}
	got := convertTypeRefToAST(ref)
	require.Equal(t, "FileDescriptor", got.Binding.Canonical)
	require.NotEqual(t, "ParcelFileDescriptor", got.Binding.Canonical)
}

// TestRegistryResolverPreservesBoundaries keeps reconstructed nested ownership.
//
// Example: Vendor.Pkg.outer.Inner remains in Vendor.Pkg after handoff.
func TestRegistryResolverPreservesBoundaries(t *testing.T) {
	t.Parallel()
	registry := resolver.NewTypeRegistry()
	registry.RegisterInPackage("Vendor.Pkg.outer.Inner", "Vendor.Pkg", &parser.ParcelableDecl{ParcName: "outer.Inner"})
	resolved := newRegistryResolver(registry)
	pkg, name, ok := resolved.Registry.TypeBoundary("Vendor.Pkg.outer.Inner")
	require.True(t, ok)
	require.Equal(t, "Vendor.Pkg", pkg)
	require.Equal(t, "outer.Inner", name)
}

// TestVersionedShapeProjectionPreservesOccurrences keeps both API variants.
//
// Example: List<Item[]> and List<Item[4]> retain their identity and bounds.
func TestVersionedShapeProjectionPreservesOccurrences(t *testing.T) {
	t.Parallel()
	binding := &parser.TypeBinding{Canonical: "first.Item", Package: "first", Type: "Item"}
	old := spec.TypeRef{Name: "List", TypeArgs: []spec.TypeRef{{Name: "Item", Binding: binding, IsArray: true}}}
	current := spec.TypeRef{Name: "List", TypeArgs: []spec.TypeRef{{Name: "Item", Binding: binding, IsArray: true, FixedSize: "4"}}}
	method := spec.MethodSpec{Params: []spec.ParamSpec{
		{Name: "items", Type: old, Direction: spec.DirectionIn, MaxAPILevel: 35},
		{Name: "items", Type: current, Direction: spec.DirectionOut, MinAPILevel: 36},
	}}
	got := convertMethodToAST(method)
	require.Len(t, got.Params, 2)
	require.Equal(t, parser.DirectionIn, got.Params[0].Direction)
	require.Equal(t, 35, got.Params[0].MaxAPILevel)
	require.Empty(t, got.Params[0].Type.TypeArgs[0].FixedSize)
	require.Equal(t, binding, got.Params[0].Type.TypeArgs[0].Binding)
	require.Equal(t, parser.DirectionOut, got.Params[1].Direction)
	require.Equal(t, 36, got.Params[1].MinAPILevel)
	require.Equal(t, "4", got.Params[1].Type.TypeArgs[0].FixedSize)
	require.Equal(t, binding, got.Params[1].Type.TypeArgs[0].Binding)
}
