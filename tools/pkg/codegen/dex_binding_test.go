package codegen

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/stretchr/testify/require"
)

// TestBoundDexDescriptorUsesKnownBoundary distinguishes nested types from packages.
//
// Example: Vendor.Pkg.Outer.Inner uses a dollar separator inside the type.
func TestBoundDexDescriptorUsesKnownBoundary(t *testing.T) {
	t.Parallel()
	bound := &parser.TypeSpecifier{Name: "Inner", Binding: &parser.TypeBinding{Canonical: "Vendor.Pkg.Outer.Inner", Package: "Vendor.Pkg", Type: "Outer.Inner"}}
	reg := resolver.NewTypeRegistry()
	reg.RegisterInPackage("Vendor.Pkg.Outer.Inner", "Vendor.Pkg", &parser.ParcelableDecl{ParcName: "Inner"})
	require.Equal(t, "LVendor/Pkg/Outer$Inner;", AIDLTypeToDexDescriptor(bound, reg, ""))
	bound.IsArray = true
	require.Equal(t, "[LVendor/Pkg/Outer$Inner;", AIDLTypeToDexDescriptor(bound, reg, ""))
	bound.Binding = &parser.TypeBinding{Canonical: "Vendor.Pkg.Outer.Inner"}
	require.Empty(t, AIDLTypeToDexDescriptor(bound, reg, ""))
	bound.Binding = &parser.TypeBinding{Unresolved: true}
	require.Empty(t, AIDLTypeToDexDescriptor(bound, reg, ""))
	bound.Binding = &parser.TypeBinding{Canonical: "missing.Item", Package: "missing", Type: "Item"}
	require.Empty(t, AIDLTypeToDexDescriptor(bound, reg, ""))
}
