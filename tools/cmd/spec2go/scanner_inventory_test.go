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
}
