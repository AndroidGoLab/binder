package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestPackageIdentityUsesDeclaration verifies package names are not inferred
// from the casing of their components.
//
// Example: Vendor.Pkg.Outer.Inner belongs to package Vendor.Pkg.
func TestPackageIdentityUsesDeclaration(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	input := filepath.Join(root, "Outer.aidl")
	require.NoError(t, os.WriteFile(input, []byte("package Vendor.Pkg; parcelable Outer { parcelable Inner { int value; } }"), 0o644))
	out := filepath.Join(root, "specs")
	require.NoError(t, runExplicitFiles(out, []string{root}, []string{input}, typeCorrectionInput{}))
	packages, err := spec.ReadAllSpecs(out)
	require.NoError(t, err)
	require.Len(t, packages, 1)
	pkg := packages["Vendor/Pkg"]
	require.NotNil(t, pkg)
	require.Equal(t, "Vendor.Pkg", pkg.AIDLPackage)
	require.Len(t, pkg.Parcelables, 2)
	require.Equal(t, "Outer", pkg.Parcelables[0].Name)
	require.Equal(t, "Outer.Inner", pkg.Parcelables[1].Name)
}
