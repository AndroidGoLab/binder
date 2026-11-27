package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

func writeCorpusFile(t *testing.T, root, relative, content string) string {
	t.Helper()
	path := filepath.Join(root, relative)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

// TestServerBackendRules checks each rule of the derivation on a
// synthetic corpus, including import resolution and skipped test mocks.
func TestServerBackendRules(t *testing.T) {
	root := t.TempDir()
	writeCorpusFile(t, root, "frameworks-base/services/java/com/x/Srv.java", `package com.x;
import android.os.IImported;
class Srv extends IImported.Stub {}
class Inner { Object o = new android.os.IQualified.Stub() {}; }
class Local extends ISamePackage.Stub {}
`)
	writeCorpusFile(t, root, "frameworks-native/tests/Mock.java", `package android.os;
class Mock extends INativeMocked.Stub {}
`)
	b, err := loadServerBackends(root)
	require.NoError(t, err)

	native := filepath.Join(root, "frameworks-native/aidl/android/os/I.aidl")
	for name, want := range map[string]string{
		"android.os.IImported":   spec.ServerBackendJava,
		"android.os.IQualified":  spec.ServerBackendJava,
		"com.x.ISamePackage":     spec.ServerBackendJava,
		"android.os.INativeOnly": spec.ServerBackendNative,
		// A stub implemented only under a test directory is a mock.
		"android.os.INativeMocked": spec.ServerBackendNative,
	} {
		require.Equal(t, want, b.backend(name, native), name)
	}
	require.Equal(t, spec.ServerBackendJava, b.backend("android.app.IFoo", filepath.Join(root, "frameworks-base/core/java/android/app/IFoo.aidl")))
	require.Equal(t, spec.ServerBackendNative, b.backend("android.hardware.IBar", filepath.Join(root, "hardware-interfaces/bar/aidl/android/hardware/IBar.aidl")))
	require.Equal(t, "", b.backend("x.IOut", "/elsewhere/x/IOut.aidl"))
	require.Equal(t, "", (*serverBackends)(nil).backend("x.IOut", native))
}

// TestServerBackendVendoredCorpus checks the derivation against the
// vendored AOSP trees for interfaces whose serving backend is known.
func TestServerBackendVendoredCorpus(t *testing.T) {
	root, err := filepath.Abs("../../pkg/3rdparty")
	require.NoError(t, err)
	if _, err := os.Stat(filepath.Join(root, "frameworks-base")); err != nil {
		t.Skipf("vendored corpus unavailable: %v", err)
	}
	b, err := loadServerBackends(root)
	require.NoError(t, err)

	for _, tc := range []struct {
		file    string
		backend string
		vintf   bool
	}{
		{"frameworks-native/libs/binder/aidl/android/content/pm/IPackageManagerNative.aidl", spec.ServerBackendJava, false},
		{"frameworks-native/cmds/dumpstate/binder/android/os/IDumpstate.aidl", spec.ServerBackendJava, false},
		{"frameworks-native/cmds/installd/binder/android/os/IInstalld.aidl", spec.ServerBackendNative, false},
		{"frameworks-av/camera/aidl/android/hardware/ICameraService.aidl", spec.ServerBackendNative, false},
		{"frameworks-av/media/libaudioclient/aidl/android/media/IAudioPolicyService.aidl", spec.ServerBackendNative, false},
		{"frameworks-base/core/java/com/android/internal/app/IAppOpsService.aidl", spec.ServerBackendJava, false},
		{"hardware-interfaces/power/stats/aidl/android/hardware/power/stats/IPowerStats.aidl", spec.ServerBackendNative, true},
	} {
		path := filepath.Join(root, tc.file)
		doc, err := parser.ParseFile(path)
		require.NoError(t, err, tc.file)
		require.Len(t, doc.Definitions, 1, tc.file)
		def := doc.Definitions[0]
		qualified := doc.Package.Name + "." + def.GetName()
		require.Equal(t, tc.backend, b.backend(qualified, path), qualified)
		require.Equal(t, tc.vintf, hasAnnotation(def.GetAnnotations(), "VintfStability"), qualified)
	}
}
