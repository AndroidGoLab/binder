package codegen

import (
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
	inventory, err := ReadNativeScannerInputs(packages, nativeRoot)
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
	inventory, err = ReadNativeScannerInputs(packages, nativeRoot)
	require.ErrorContains(t, err, "native scanner scan requires")
	require.False(t, inventory.Required(NativeScannerDescriptor, "scan", 0, scannerPackage+".SingleScanSettings"))
}
