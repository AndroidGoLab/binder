package resolver

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestTypeRegistryBoundaryRetainsOwnership separates nested types from packages.
//
// Example: an uppercase package may contain lowercase and nested types.
func TestTypeRegistryBoundaryRetainsOwnership(t *testing.T) {
	t.Parallel()
	r := NewTypeRegistry()
	r.RegisterInPackage("Vendor.Pkg.outer.Inner", "Vendor.Pkg", &parser.ParcelableDecl{ParcName: "Inner"})
	pkg, name, ok := r.TypeBoundary("Vendor.Pkg.outer.Inner")
	require.True(t, ok)
	require.Equal(t, "Vendor.Pkg", pkg)
	require.Equal(t, "outer.Inner", name)
	r.Register("Vendor.Pkg.outer.Inner", &parser.ParcelableDecl{ParcName: "Inner"})
	_, _, ok = r.TypeBoundary("Vendor.Pkg.outer.Inner")
	require.False(t, ok)
}
