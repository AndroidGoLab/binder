package codegen

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestNativeScannerInventoryAdmitsOnlySourceBoundInputs verifies the shared Go/CLI inventory.
//
// Example: a same-named method on another interface or a wrong parameter identity is not admitted.
func TestNativeScannerInventoryAdmitsOnlySourceBoundInputs(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	specs, err := spec.ReadAllSpecs(filepath.Join(root, "specs", scannerNativePath))
	require.NoError(t, err)
	pkg := specs[scannerNativePath]
	require.NotNil(t, pkg)
	packages := []*spec.PackageSpec{pkg}
	nativeRoot := filepath.Join(root, "native_impls")
	inventory, err := ReadNativeScannerInputs(packages, nativeRoot, root, t.TempDir())
	require.NoError(t, err)
	for _, method := range []string{"scan", "scanRequest", "startPnoScan"} {
		identity := scannerPackage + ".SingleScanSettings"
		wrong := scannerPackage + ".PnoSettings"
		if method == "startPnoScan" {
			identity, wrong = wrong, identity
		}
		require.True(t, inventory.Required(NativeScannerDescriptor, method, 0, identity))
		require.False(t, inventory.Required(NativeScannerDescriptor, method, 0, wrong))
		require.False(t, inventory.Required(NativeScannerDescriptor, method, 1, identity))
		require.False(t, inventory.Required(NativeScannerDescriptor+"Other", method, 0, identity))
	}
	require.False(t, inventory.Required(NativeScannerDescriptor, "other", 0, scannerPackage+".SingleScanSettings"))

	for _, iface := range pkg.Interfaces {
		if iface.Descriptor != NativeScannerDescriptor {
			continue
		}
		for _, method := range iface.Methods {
			if method.Name == "scan" {
				method.Params[0].Type.Binding = nil
			}
		}
	}
	inventory, err = ReadNativeScannerInputs(packages, nativeRoot, root, t.TempDir())
	require.ErrorContains(t, err, "native scanner scan requires")
	require.False(t, inventory.Required(NativeScannerDescriptor, "scan", 0, scannerPackage+".SingleScanSettings"))
}

// TestNativeScannerInventoryRejectsEmittedOwners checks physical identity before using source bodies.
//
// Example: a symlink to the proxy module root fails, but its maintained native_impls child passes.
func TestNativeScannerInventoryRejectsEmittedOwners(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	specs, err := spec.ReadAllSpecs(filepath.Join(root, "specs", scannerNativePath))
	require.NoError(t, err)
	packages := []*spec.PackageSpec{specs[scannerNativePath]}
	nativeRoot := filepath.Join(root, "native_impls")
	alternate := t.TempDir()
	alternatePackage := filepath.Join(alternate, scannerNativePath)
	require.NoError(t, os.MkdirAll(alternatePackage, 0o755))
	for _, name := range scannerNativeTypes {
		filename := AIDLToGoFileName(name)
		body, err := os.ReadFile(filepath.Join(nativeRoot, scannerNativePath, filename))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(alternatePackage, filename), body, 0o600))
	}
	alias := filepath.Join(t.TempDir(), "emitted-link")
	require.NoError(t, os.Symlink(alternate, alias))
	notYetEmitted := filepath.Join(t.TempDir(), "future-output")
	aliasedPackageOwner := t.TempDir()
	aliasPackage := filepath.Join(aliasedPackageOwner, scannerNativePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(aliasPackage), 0o755))
	require.NoError(t, os.Symlink(alternatePackage, aliasPackage))
	for _, tc := range []struct {
		source, output, message string
	}{
		{"", root, "native scanner inputs require -native-impls"},
		{t.TempDir(), root, "native scanner source directory"},
		{alternate, alternate, "native scanner source is an emitted Go output"},
		{alias, alternate, "native scanner source is an emitted Go output"},
		{alternate, alias, "native scanner source is an emitted Go output"},
		{alternate, aliasedPackageOwner, "native scanner source is an emitted Go output"},
		{nativeRoot, root, ""},
		{alternate, notYetEmitted, ""},
	} {
		inventory, err := ReadNativeScannerInputs(packages, tc.source, root, tc.output)
		admitted := inventory.Required(NativeScannerDescriptor, "scan", 0, scannerPackage+".SingleScanSettings")
		if tc.message == "" {
			require.NoError(t, err)
			require.True(t, admitted)
			continue
		}
		require.ErrorContains(t, err, tc.message)
		require.False(t, admitted)
	}
}
