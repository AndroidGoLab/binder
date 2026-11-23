package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestScannerGeneratorRejectsMissingNativeBodies exercises the real generator entrypoint.
//
// Example: an unchanged native overlay does not admit Scan when PnoNetwork's source is missing.
func TestScannerGeneratorRejectsMissingNativeBodies(t *testing.T) {
	const scannerPath = "android/net/wifi/nl80211"
	root := filepath.Join("..", "..", "..")
	specsDir := t.TempDir()
	pkgDir := filepath.Join(specsDir, scannerPath)
	require.NoError(t, os.MkdirAll(pkgDir, 0o755))
	for _, name := range []string{"spec.yaml", "overlay.yaml"} {
		data, err := os.ReadFile(filepath.Join(root, "specs", scannerPath, name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(pkgDir, name), data, 0o600))
	}
	missingRoot := t.TempDir()
	sourceDir := filepath.Join(missingRoot, scannerPath)
	require.NoError(t, os.MkdirAll(sourceDir, 0o755))
	for _, name := range []string{"singlescansettings.go", "pnosettings.go", "channelsettings.go", "hiddennetwork.go"} {
		data, err := os.ReadFile(filepath.Join(root, "native_impls", scannerPath, name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(sourceDir, name), data, 0o600))
	}
	for _, tc := range []struct{ root, message string }{
		{"", "native scanner inputs require -native-impls"},
		{missingRoot, "native scanner body PnoNetwork"},
	} {
		output := filepath.Join(t.TempDir(), "output")
		err := run(specsDir, output, tc.root)
		require.ErrorContains(t, err, tc.message)
		_, err = os.Stat(output)
		require.ErrorIs(t, err, os.ErrNotExist)
	}

	// A complete maintained input reaches output setup instead of failing provenance.
	outputFile := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(outputFile, []byte("unchanged"), 0o600))
	require.ErrorContains(t, run(specsDir, outputFile, filepath.Join(root, "native_impls")), "creating output directory")

	// A separate CLI destination must not make its module's emitted Go tree a native input.
	emitted := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(emitted, "go.mod"), []byte("module github.com/AndroidGoLab/binder\n"), 0o600))
	emittedPackage := filepath.Join(emitted, scannerPath)
	require.NoError(t, os.MkdirAll(emittedPackage, 0o755))
	for _, name := range []string{"singlescansettings.go", "pnosettings.go", "channelsettings.go", "hiddennetwork.go", "pnonetwork.go"} {
		data, err := os.ReadFile(filepath.Join(root, "native_impls", scannerPath, name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(emittedPackage, name), data, 0o600))
	}
	alias := filepath.Join(t.TempDir(), "module-link")
	require.NoError(t, os.Symlink(emitted, alias))
	foreign := filepath.Join(emitted, "foreign")
	require.NoError(t, os.Mkdir(foreign, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(foreign, "go.mod"), []byte("module example.org/foreign\n"), 0o600))
	t.Chdir(foreign)
	for _, nativeRoot := range []string{emitted, alias} {
		output := filepath.Join(t.TempDir(), "output")
		err := run(specsDir, output, nativeRoot)
		require.ErrorContains(t, err, "native scanner source is an emitted Go output")
		_, err = os.Stat(output)
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	alternate := t.TempDir()
	alternatePackage := filepath.Join(alternate, scannerPath)
	require.NoError(t, os.MkdirAll(alternatePackage, 0o755))
	entries, err := os.ReadDir(emittedPackage)
	require.NoError(t, err)
	require.Len(t, entries, 5)
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(emittedPackage, entry.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(alternatePackage, entry.Name()), data, 0o600))
	}
	require.ErrorContains(t, run(specsDir, outputFile, alternate), "creating output directory")
	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	require.Equal(t, "unchanged", string(data))
}
