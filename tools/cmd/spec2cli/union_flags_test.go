package main

import (
	"bytes"
	"os"
	"os/exec"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestCLIUnionTagFlag checks that flattening never hides the union selector.
//
// Example: --config-interface-id-tag selects nativeif without changing default arm zero.
func TestCLIUnionTagFlag(t *testing.T) {
	if os.Getenv("BINDER_CLI_UNION_CHILD") != "1" {
		t.Parallel()
		exe, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.Command(exe, "-test.run=^TestCLIUnionTagFlag$")
		cmd.Env = append(os.Environ(), "BINDER_CLI_UNION_CHILD=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}
	const aidlPkg = "android.hardware.automotive.can"
	const importPath = "github.com/AndroidGoLab/binder/android/hardware/automotive/can"
	knownStructs = make(map[string]*structInfo)
	knownEnums = make(map[string]bool)
	ps := &spec.PackageSpec{
		AIDLPackage: aidlPkg,
		Unions: []spec.UnionSpec{{Name: "BusConfig.InterfaceId"}},
		Enums: []spec.EnumSpec{{Name: "BusConfig.InterfaceId.Tag"}},
	}
	collectStructsAndEnums(ps, importPath, "can")
	si := knownStructs[importPath+":BusConfigInterfaceId"]
	require.NotNil(t, si)
	gc := &genContext{iface: &interfaceInfo{ImportPath: importPath}, ifaceAlias: "can", importAliases: map[string]string{importPath: "can"}, aliasCounts: map[string]int{"can": 1}}
	var src bytes.Buffer
	writeStructFlags(&src, "config-interface-id", si, gc, 1)
	require.Contains(t, src.String(), `cmd.Flags().Int32("config-interface-id-tag", 0,`)
	src.Reset()
	writeStructExtraction(&src, "BusConfigInterfaceId", "config-interface-id", "flagID", gc, 1)
	require.Contains(t, src.String(), `cmd.Flags().GetInt32("config-interface-id-tag")`)
	require.Contains(t, src.String(), `flagID.Tag = can.BusConfigInterfaceIdTag(`)
}
