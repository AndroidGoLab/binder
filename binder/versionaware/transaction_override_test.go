package versionaware

import (
	"context"
	"debug/elf"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware/dex"
	"github.com/stretchr/testify/require"
)

// TestSurfaceComposerAndroid14R35 verifies the explicitly selected contract.
//
// Example: resolving native SurfaceComposer methods absent from framework JARs.
func TestSurfaceComposerAndroid14R35(t *testing.T) {
	cfg := Options{OptionSurfaceComposerAndroid14R35()}.config()
	tr := &Transport{supplemental: VersionTable{"android.gui.ISurfaceComposer": {"getPhysicalDisplayIds": 2, "other": 3}}, overrides: cfg.TransactionCodes, surfaceComposerCapture: cfg.SurfaceComposerCapture}
	for method, want := range map[string]binder.TransactionCode{"getPhysicalDisplayIds": 6, "captureDisplayById": 26, "other": 3} {
		code, err := tr.ResolveCode(context.Background(), "android.gui.ISurfaceComposer", method)
		require.NoError(t, err)
		require.Equal(t, want, code)
	}
	_, err := tr.ResolveCode(context.Background(), "android.gui.ISurfaceComposer", "missing")
	require.Error(t, err)
}

// TestSurfaceComposerR35SignatureOverridesExtracted checks the selected contract.
//
// Example: an unrelated extracted signature cannot change capture serialization.
func TestSurfaceComposerR35SignatureOverridesExtracted(t *testing.T) {
	cfg := Options{OptionSurfaceComposerAndroid14R35()}.config()
	tr := &Transport{overrides: cfg.TransactionCodes, surfaceComposerCapture: cfg.SurfaceComposerCapture, sourceMethods: map[string]sourceInterface{
		"android.gui.ISurfaceComposer": {Codes: dex.TransactionCodes{"other": 3}, Signatures: dex.MethodSignatures{"other": {"I"}}},
	}}
	meta, err := tr.ResolveMethod(t.Context(), "android.gui.ISurfaceComposer", "captureDisplayById")
	require.NoError(t, err)
	require.Equal(t, []string{"J", "Landroid/gui/CaptureArgs;", "Landroid/gui/IScreenCaptureListener;"}, meta.Signature)
	meta, err = tr.ResolveMethod(t.Context(), "android.gui.ISurfaceComposer", "getPhysicalDisplayIds")
	require.NoError(t, err)
	require.Equal(t, []string{}, meta.Signature)
	meta, err = tr.ResolveMethod(t.Context(), "android.gui.ISurfaceComposer", "other")
	require.NoError(t, err)
	require.Equal(t, []string{"I"}, meta.Signature)
}

func TestStructuredSurfaceComposerDoesNotResolveLegacyCapture(t *testing.T) {
	t.Parallel()

	cfg := config{}
	cfg.selectSurfaceComposerCapture(binder.SurfaceComposerCaptureStructured)
	tr := &Transport{
		supplemental: VersionTable{"android.gui.ISurfaceComposer": {"captureDisplayById": 27, "getPhysicalDisplayIds": 13}},
		overrides:    cfg.TransactionCodes, surfaceComposerCapture: cfg.SurfaceComposerCapture,
	}
	code, err := tr.ResolveCode(t.Context(), "android.gui.ISurfaceComposer", "getPhysicalDisplayIds")
	require.NoError(t, err)
	require.EqualValues(t, 6, code)
	code, err = tr.ResolveCode(t.Context(), "android.gui.ISurfaceComposer", "captureDisplayById")
	require.ErrorContains(t, err, "CaptureDisplayByIdSync")
	require.Zero(t, code)
}

// TestRecognizeSurfaceComposer verifies the verified device contract boundary.
//
// Example: a different library must not enable native capture.
func TestRecognizeSurfaceComposer(t *testing.T) {
	verified := surfaceComposerLibrary{API: 34, Class: elf.ELFCLASS64, Machine: elf.EM_AARCH64, BuildID: "e1a469cf6fa0276c7bb104f53fc1f463", Symbols: map[string]bool{
		"_ZN7android3gui17BpSurfaceComposer18captureDisplayByIdElRKNS0_11CaptureArgsERKNS_2spINS0_22IScreenCaptureListenerEEE": true,
		"_ZN7android3gui17BpSurfaceComposer21getPhysicalDisplayIdsEPNSt3__16vectorIlNS2_9allocatorIlEEEE":                      true,
		"_ZNK7android3gui11CaptureArgs13writeToParcelEPNS_6ParcelE":                                                            true,
	}}
	require.Equal(t, binder.SurfaceComposerCaptureAndroid14R35, verified.captureProfile())
	wrongAPI := verified
	wrongAPI.API = 35
	require.Equal(t, binder.SurfaceComposerCaptureUnknown, wrongAPI.captureProfile())
	wrongArch := verified
	wrongArch.Machine = elf.EM_X86_64
	require.Equal(t, binder.SurfaceComposerCaptureUnknown, wrongArch.captureProfile())
	wrongClass := verified
	wrongClass.Class = elf.ELFCLASS32
	require.Equal(t, binder.SurfaceComposerCaptureUnknown, wrongClass.captureProfile())
	wrongBuild := verified
	wrongBuild.BuildID = "unknown"
	require.Equal(t, binder.SurfaceComposerCaptureUnknown, wrongBuild.captureProfile())
	for symbol := range verified.Symbols {
		missingSymbol := verified
		missingSymbol.Symbols = make(map[string]bool, len(verified.Symbols))
		for present := range verified.Symbols {
			missingSymbol.Symbols[present] = present != symbol
		}
		require.Equal(t, binder.SurfaceComposerCaptureUnknown, missingSymbol.captureProfile(), "missing %s", symbol)
	}
}

// TestUnselectedSurfaceComposerPreservesResolvedCodes checks ordinary lookup.
//
// Example: a caller may resolve its own capture contract from a cached table.
func TestUnselectedSurfaceComposerPreservesResolvedCodes(t *testing.T) {
	tr := &Transport{supplemental: VersionTable{"android.gui.ISurfaceComposer": {"getPhysicalDisplayIds": 6, "captureDisplayById": 26, "other": 7}}}
	code, err := tr.ResolveCode(context.Background(), "android.gui.ISurfaceComposer", "captureDisplayById")
	require.NoError(t, err)
	require.Equal(t, binder.TransactionCode(26), code)
	code, err = tr.ResolveCode(context.Background(), "android.gui.ISurfaceComposer", "getPhysicalDisplayIds")
	require.NoError(t, err)
	require.Equal(t, binder.TransactionCode(6), code)
	code, err = tr.ResolveCode(context.Background(), "android.gui.ISurfaceComposer", "other")
	require.NoError(t, err)
	require.Equal(t, binder.TransactionCode(7), code)
	tr = &Transport{}
	tr.MergeTable(VersionTable{"android.gui.ISurfaceComposer": {"captureDisplayById": 26}})
	code, err = tr.ResolveCode(context.Background(), "android.gui.ISurfaceComposer", "captureDisplayById")
	require.NoError(t, err)
	require.Equal(t, binder.TransactionCode(26), code)
}

// TestCheckSurfaceComposerContract checks explicit validation and diagnostics.
//
// Example: reject capture before registration when the native contract is unknown.
func TestCheckSurfaceComposerContract(t *testing.T) {
	unknown := &Transport{apiLevel: 34, surfaceComposerDiagnostic: "unrecognized build"}
	err := unknown.CheckSurfaceComposerAndroid14R35()
	require.ErrorContains(t, err, "API 34")
	require.ErrorContains(t, err, "/system/lib64/libgui.so")
	require.ErrorContains(t, err, "unrecognized build")
	require.NoError(t, (&Transport{surfaceComposerCapture: binder.SurfaceComposerCaptureAndroid14R35}).CheckSurfaceComposerAndroid14R35())
}

// TestSurfaceComposerDefinedSymbols excludes imported functions from evidence.
//
// Example: an undefined capture symbol does not identify a client implementation.
func TestSurfaceComposerDefinedSymbols(t *testing.T) {
	symbols := surfaceComposerDefinedSymbols([]elf.Symbol{{Name: surfaceComposerCaptureSymbol, Section: elf.SHN_UNDEF}, {Name: surfaceComposerIDsSymbol, Section: 1}})
	require.False(t, symbols[surfaceComposerCaptureSymbol])
	require.True(t, symbols[surfaceComposerIDsSymbol])
}

// TestSurfaceComposerAndroid14R35RejectsOtherAPI checks the profile boundary.
//
// Example: an Android 15 transport must not use the Android 14 contract.
func TestSurfaceComposerAndroid14R35RejectsOtherAPI(t *testing.T) {
	_, err := NewTransport(context.Background(), nil, 35, OptionSurfaceComposerAndroid14R35())
	require.ErrorContains(t, err, "requires API 34")
}

// TestSurfaceComposerAndroid14R35Capability requires explicit profile selection.
//
// Example: a capture client can reject unknown native wire contracts.
func TestSurfaceComposerAndroid14R35Capability(t *testing.T) {
	cfg := Options{OptionSurfaceComposerAndroid14R35()}.config()
	require.True(t, (&Transport{surfaceComposerCapture: cfg.SurfaceComposerCapture}).UsesSurfaceComposerAndroid14R35())
	require.False(t, (&Transport{}).UsesSurfaceComposerAndroid14R35())
	require.False(t, (&Transport{overrides: VersionTable{"android.gui.ISurfaceComposer": {"getPhysicalDisplayIds": 6, "captureDisplayById": 26}}}).UsesSurfaceComposerAndroid14R35())
	selected := (&Transport{apiLevel: 34, surfaceComposerCapture: binder.SurfaceComposerCaptureAndroid14R35}).ProtocolCapabilities()
	require.Equal(t, binder.SurfaceComposerCaptureAndroid14R35, selected.SurfaceComposerCapture)
	unknown := (&Transport{apiLevel: 34}).ProtocolCapabilities()
	require.Equal(t, binder.SurfaceComposerCaptureUnknown, unknown.SurfaceComposerCapture)
	require.Equal(t, 34, unknown.APILevel)
}
