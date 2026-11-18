package main

import (
	"bytes"
	"os"
	"os/exec"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestIncompleteCLIUsesClearAndPresence checks command source for a confined identity.
//
// Example: the setter has no mode flag and the getter uses only a presence sentinel.
func TestIncompleteCLIUsesClearAndPresence(t *testing.T) {
	if os.Getenv("BINDER_CLI_CONFINEMENT_CHILD") != "1" {
		t.Parallel()
		executable, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.Command(executable, "-test.run=^TestIncompleteCLIUsesClearAndPresence$")
		cmd.Env = append(os.Environ(), "BINDER_CLI_CONFINEMENT_CHILD=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	incompleteCLIParcelables = map[string]bool{"android.view.Display.Mode": true}
	knownStructs = map[string]*structInfo{"github.com/AndroidGoLab/binder/android/view:DisplayMode": {}}
	ref := spec.TypeRef{Name: "Display.Mode", Binding: &parser.TypeBinding{Canonical: "android.view.Display.Mode", Package: "android.view", Type: "Display.Mode"}}
	iface := &interfaceInfo{ImportPath: "github.com/AndroidGoLab/binder/android/hardware/display"}
	gc := &genContext{iface: iface, importAliases: map[string]string{}, aliasCounts: map[string]int{}}
	var src bytes.Buffer
	writeMethodCmd(&src, iface, "display", convertMethodSpec(spec.MethodSpec{Name: "setMode", Params: []spec.ParamSpec{{Name: "mode", Type: ref}}}, "android.hardware.display"), gc)
	require.Contains(t, src.String(), "var flagMode *view.DisplayMode")
	require.NotContains(t, src.String(), `Flags().String("mode"`)
	src.Reset()
	writeMethodCmd(&src, iface, "display", convertMethodSpec(spec.MethodSpec{Name: "getMode", ReturnType: ref}, "android.hardware.display"), gc)
	require.Contains(t, src.String(), "errors.Is(err, parcel.ErrIncompleteResult)")
	require.Contains(t, src.String(), `f.Value("present", present)`)
	ref.IsArray = true
	src.Reset()
	writeMethodCmd(&src, iface, "display", convertMethodSpec(spec.MethodSpec{Name: "getModes", ReturnType: ref}, "android.hardware.display"), gc)
	require.NotContains(t, src.String(), "ErrIncompleteResult")
	require.Contains(t, src.String(), `f.Value("result", result)`)
}
