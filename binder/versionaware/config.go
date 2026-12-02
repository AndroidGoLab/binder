package versionaware

import (
	"os"
	"path/filepath"

	"github.com/AndroidGoLab/binder/binder"
)

// defaultCachePath returns the default location for caching resolved
// transaction code tables: .binder_cache/codes.gob under os.TempDir(),
// which honours $TMPDIR (Termux sets it to the app's own tmp directory).
// A location that cannot be written falls back to an in-memory table.
func defaultCachePath() string {
	return filepath.Join(os.TempDir(), ".binder_cache", "codes.gob")
}

// config selects transaction metadata sources, cache and capture capabilities.
//
// Example: restrict source discovery to the Android inventory for a target daemon.
type config struct {
	// CachePath is the file path where the resolved VersionTable
	// is cached. Empty string disables caching.
	CachePath                 string
	AndroidMethodSources      bool
	TransactionCodes          VersionTable
	SurfaceComposerCapture    binder.SurfaceComposerCapture
	SurfaceComposerDiagnostic string
}
