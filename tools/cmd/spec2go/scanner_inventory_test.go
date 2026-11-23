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
	t.Parallel()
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
		err := run(specsDir, output, tc.root, false, "", 36)
		require.ErrorContains(t, err, tc.message)
		_, err = os.Stat(output)
		require.ErrorIs(t, err, os.ErrNotExist)
	}

	// The checkout's emitted package is not maintained input, even for a different output owner.
	moduleRoot, err := filepath.Abs(root)
	require.NoError(t, err)
	moduleAlias := filepath.Join(t.TempDir(), "module-alias")
	require.NoError(t, os.Symlink(moduleRoot, moduleAlias))
	for _, name := range []string{"singlescansettings.go", "pnosettings.go", "channelsettings.go", "hiddennetwork.go", "pnonetwork.go"} {
		require.FileExists(t, filepath.Join(moduleRoot, scannerPath, name))
	}
	for _, nativeRoot := range []string{moduleRoot, moduleAlias} {
		output := t.TempDir()
		// Keep a baseline RED from copying the entire Binder checkout.
		sentinel := filepath.Join(output, "android")
		require.NoError(t, os.WriteFile(sentinel, []byte("unchanged"), 0o600))
		err := run(specsDir, output, nativeRoot, false, "", 36)
		entries, readErr := os.ReadDir(output)
		require.NoError(t, readErr)
		require.Len(t, entries, 1)
		require.Equal(t, "android", entries[0].Name())
		data, readErr := os.ReadFile(sentinel)
		require.NoError(t, readErr)
		require.Equal(t, "unchanged", string(data))
		require.ErrorContains(t, err, "native scanner source is an emitted Go output")
	}

	// Use a disposable output owner so the unfixed route cannot write into the repository.
	emitted := t.TempDir()
	emittedPackage := filepath.Join(emitted, scannerPath)
	require.NoError(t, os.MkdirAll(emittedPackage, 0o755))
	for _, name := range []string{"singlescansettings.go", "pnosettings.go", "channelsettings.go", "hiddennetwork.go", "pnonetwork.go"} {
		data, err := os.ReadFile(filepath.Join(root, "native_impls", scannerPath, name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(emittedPackage, name), data, 0o600))
	}
	alias := filepath.Join(t.TempDir(), "output-link")
	require.NoError(t, os.Symlink(emitted, alias))
	for _, nativeRoot := range []string{emitted, alias} {
		require.ErrorContains(t, run(specsDir, emitted, nativeRoot, false, "", 36), "native scanner source is an emitted Go output")
		entries, err := os.ReadDir(emittedPackage)
		require.NoError(t, err)
		require.Len(t, entries, 5)
		for _, entry := range entries {
			expected, err := os.ReadFile(filepath.Join(root, "native_impls", scannerPath, entry.Name()))
			require.NoError(t, err)
			actual, err := os.ReadFile(filepath.Join(emittedPackage, entry.Name()))
			require.NoError(t, err)
			require.Equal(t, expected, actual, entry.Name())
		}
	}
	output := filepath.Join(t.TempDir(), "alternate-output")
	require.NoError(t, run(specsDir, output, emitted, false, "", 36))
	require.FileExists(t, filepath.Join(output, scannerPath, "iwifiscannerimpl.go"))
	copied, err := os.ReadFile(filepath.Join(output, scannerPath, "pnonetwork.go"))
	require.NoError(t, err)
	source, err := os.ReadFile(filepath.Join(emittedPackage, "pnonetwork.go"))
	require.NoError(t, err)
	require.Equal(t, source, copied)
}
