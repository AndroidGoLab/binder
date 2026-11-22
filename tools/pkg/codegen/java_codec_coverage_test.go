package codegen

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

// TestIncompleteParcelablesConfinesUnsupportedWireKinds verifies that source scope and coverage are independent.
//
// Example: a selected Bundle layout is nominal, and the same legacy layout is untouched.
func TestIncompleteParcelablesConfinesUnsupportedWireKinds(t *testing.T) {
	t.Parallel()
	pkg := &spec.PackageSpec{AIDLPackage: "android.net", Parcelables: []spec.ParcelableSpec{
		{Name: "Network", ConfinedJavaCodec: true, JavaWireFormat: []spec.JavaWireField{{Name: "NetId", WriteMethod: "int32"}}},
		{Name: "LinkAddress", ConfinedJavaCodec: true, JavaWireNotes: []string{"skipped write"}, JavaWireFormat: []spec.JavaWireField{{Name: "Prefix", WriteMethod: "int32"}}},
		{Name: "HotspotNetwork", ConfinedJavaCodec: true, JavaWireFormat: []spec.JavaWireField{{Name: "Extras", WriteMethod: "bundle"}}},
		{Name: "Legacy", JavaWireFormat: []spec.JavaWireField{{Name: "Extras", WriteMethod: "bundle"}}},
	}}
	require.Equal(t, map[string]bool{"android.net.LinkAddress": true, "android.net.HotspotNetwork": true}, IncompleteParcelables([]*spec.PackageSpec{pkg}, NativeScannerInputs{}))
}
