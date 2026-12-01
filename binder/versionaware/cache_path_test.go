package versionaware

import (
	"path/filepath"
	"testing"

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

// TestMethodCacheRoundTrip verifies current snapshots retain parameter presence.
func TestMethodCacheRoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "codes.gob")
	want := map[string]sourceInterface{"test.IService": {
		Path:       "framework.jar",
		Codes:      map[string]uint32{"empty": 42, "unknown": 43},
		Signatures: map[string][]string{"empty": {}},
	}}
	require.NoError(t, writeMethodCache(path, "current epoch", want))
	require.Nil(t, readMethodCache(t.Context(), path, "replaced epoch"))
	tr := &Transport{sourceMethods: readMethodCache(t.Context(), path, "current epoch")}
	empty, err := tr.ResolveMethod(t.Context(), "test.IService", "empty")
	require.NoError(t, err)
	require.EqualValues(t, 42, empty.Code)
	require.NotNil(t, empty.Signature)
	require.Empty(t, empty.Signature)
	unknown, err := tr.ResolveMethod(t.Context(), "test.IService", "unknown")
	require.NoError(t, err)
	require.EqualValues(t, 43, unknown.Code)
	require.Nil(t, unknown.Signature)
}
