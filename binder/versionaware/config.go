package versionaware

import (
	"os"
	"path/filepath"
)

// defaultCachePath returns the default location for caching resolved
// transaction code tables: .binder_cache/codes.gob under os.TempDir(),
// which honours $TMPDIR (Termux sets it to the app's own tmp directory).
// A location that cannot be written falls back to an in-memory table.
func defaultCachePath() string {
	return filepath.Join(os.TempDir(), ".binder_cache", "codes.gob")
}

type config struct {
	// CachePath is the file path where the resolved VersionTable
	// is cached. Empty string disables caching.
	CachePath                   string
	TransactionCodes            VersionTable
	SurfaceComposerAndroid14R35 bool
	SurfaceComposerDiagnostic   string
}
