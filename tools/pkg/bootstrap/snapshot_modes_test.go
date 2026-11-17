package bootstrap

import (
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// Mode fixtures retain readable inputs while preventing directory population
// after finalization. Special bits distinguish source metadata from copied modes.
//
// Example: Perm intentionally omits the source fixture's setuid/setgid/sticky bits.
const (
	snapshotFixtureDirectoryMode fs.FileMode = fs.ModeSetgid | fs.ModeSticky | 0555
	snapshotFixtureFileMode fs.FileMode = fs.ModeSetuid | fs.ModeSetgid | 0444
	snapshotFixtureWritableDirectory fs.FileMode = 0700
)

// modeFixtureRoot opens only a test-owned directory and releases it before TempDir.
//
// Example: cleanup never chmods or removes an original project directory.
func modeFixtureRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	// Release this fixture's root before its directory is retired.
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	return root
}

// restoreModeFixture permits removal of a deliberately finalized readonly tree.
//
// Example: a failed copy may not yet have created the destination child.
func restoreModeFixture(
	t *testing.T,
	root *os.Root,
	path string,
) {
	t.Helper()
	// Restore only fixture-owned directories while their root handle is still open.
	t.Cleanup(func() {
		err := root.Chmod(path, snapshotFixtureWritableDirectory)
		if !errors.Is(err, os.ErrNotExist) { require.NoError(t, err) }
	})
}

// snapshotModeRecord locates one wire entry without adding mode normalization.
//
// Example: exact fs.FileMode equality catches a source-special-bit record leak.
func snapshotModeRecord(
	t *testing.T,
	records []SnapshotEntry,
	path string,
) SnapshotEntry {
	t.Helper()
	for _, record := range records {
		if string(record.Path) == path { return record }
	}
	t.Fatalf("missing snapshot record %q", path)
	return SnapshotEntry{}
}

// testSnapshotFinalModes exercises the real shared walker on actual files/links.
//
// Example: the readonly nested directory must contain its copied child before sealing.
func testSnapshotFinalModes(
	t *testing.T,
	mode SnapshotMode,
) {
	t.Helper()
	source := modeFixtureRoot(t)
	destination := modeFixtureRoot(t)
	require.NoError(t, source.Mkdir("readonly", snapshotFixtureWritableDirectory))
	restoreModeFixture(t, source, "readonly")
	restoreModeFixture(t, destination, "readonly")
	content := []byte("package fixture\n")
	require.NoError(t, source.WriteFile("readonly/input.go", content, 0600))
	require.NoError(t, source.Symlink("readonly/input.go", "alias.go"))
	require.NoError(t, source.Chmod("readonly/input.go", snapshotFixtureFileMode))
	require.NoError(t, source.Chmod("readonly", snapshotFixtureDirectoryMode))
	originalFile, err := source.Lstat("readonly/input.go")
	require.NoError(t, err)
	originalDirectory, err := source.Lstat("readonly")
	require.NoError(t, err)
	// A host that cannot retain these fixture bits has not exercised this regression.
	require.Equal(t, snapshotFixtureFileMode, originalFile.Mode())
	require.Equal(t, fs.ModeDir | snapshotFixtureDirectoryMode, originalDirectory.Mode())
	records, err := CopySnapshot(source, destination, mode)
	require.NoError(t, err)
	for _, path := range []string{"readonly", "readonly/input.go", "alias.go"} {
		actual, err := destination.Lstat(path)
		require.NoError(t, err)
		record := snapshotModeRecord(t, records, path)
		require.Equal(t, actual.Mode(), record.Mode, path)
		if actual.IsDir() || actual.Mode()&os.ModeSymlink != 0 {
			require.Zero(t, record.Size, path)
			require.Empty(t, record.SHA256, path)
		}
	}
	copiedDirectory, err := destination.Lstat("readonly")
	require.NoError(t, err)
	require.Equal(t, fs.ModeDir | originalDirectory.Mode().Perm(), copiedDirectory.Mode())
	copiedFile, err := destination.Lstat("readonly/input.go")
	require.NoError(t, err)
	require.Equal(t, originalFile.Mode().Perm(), copiedFile.Mode())
	require.False(t, os.SameFile(originalFile, copiedFile), "copy must not link writable original data")
	copied, err := destination.ReadFile("readonly/input.go")
	require.NoError(t, err)
	require.Equal(t, content, copied)
	alias, err := destination.Readlink("alias.go")
	require.NoError(t, err)
	require.Equal(t, "readonly/input.go", alias)
	require.Equal(t, []byte(alias), snapshotModeRecord(t, records, "alias.go").Link)
	unchangedFile, err := source.Lstat("readonly/input.go")
	require.NoError(t, err)
	require.Equal(t, originalFile.Mode(), unchangedFile.Mode())
	unchangedDirectory, err := source.Lstat("readonly")
	require.NoError(t, err)
	require.Equal(t, originalDirectory.Mode(), unchangedDirectory.Mode())
	unchanged, err := source.ReadFile("readonly/input.go")
	require.NoError(t, err)
	require.Equal(t, content, unchanged)
}

// TestCopySnapshotFullFinalModes binds full-copy records to actual copied metadata.
//
// Example: a source setuid bit is not falsely asserted on a Perm-only copy.
func TestCopySnapshotFullFinalModes(t *testing.T) {
	t.Parallel()
	testSnapshotFinalModes(t, FullInputs)
}

// TestCopySnapshotBaselineFinalModes retains the same mode semantics for baseline.
//
// Example: baseline readonly Go inputs are populated before directory finalization.
func TestCopySnapshotBaselineFinalModes(t *testing.T) {
	t.Parallel()
	testSnapshotFinalModes(t, ComparisonBaseline)
}
