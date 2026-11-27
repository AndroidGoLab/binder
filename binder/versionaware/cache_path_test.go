package versionaware

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/stretchr/testify/require"
)

// TestDefaultCachePathHonoursTMPDIR: the default follows os.TempDir(), so a
// device process with $TMPDIR (Termux) and host tests under ~/tmp both get a
// writable location instead of Android's read-only /tmp.
func TestDefaultCachePathHonoursTMPDIR(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	require.Equal(t, filepath.Join(dir, ".binder_cache", "codes.gob"), Options{}.config().CachePath)
}

// TestUnwritableCacheFallsBackToMemory: a location that cannot be written
// reports false, and a Transport stops using it after the first attempt, so
// the one debug log is never repeated.
func TestUnwritableCacheFallsBackToMemory(t *testing.T) {
	parent := t.TempDir()
	blocker := filepath.Join(parent, "file")
	require.NoError(t, os.WriteFile(blocker, nil, 0o644))
	unwritable := filepath.Join(blocker, ".binder_cache", "codes.gob")
	table := VersionTable{"android.os.IServiceManager": {"checkService": binder.TransactionCode(2)}}

	require.False(t, saveCachedTable(context.Background(), unwritable, "fp", table, nil))
	writable := filepath.Join(parent, "ok", "codes.gob")
	require.True(t, saveCachedTable(context.Background(), writable, "fp", table, nil))

	tr := &Transport{cachePath: unwritable, table: table, ScannedJARs: map[string]bool{}}
	tr.saveCache(context.Background())
	require.Empty(t, tr.cachePath, "transport keeps retrying an unwritable cache")
	tr.saveCache(context.Background()) // no path: no second attempt or log
	require.NotNil(t, tr.table)
}
