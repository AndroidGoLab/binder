package bootstrap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/recovery"
	"github.com/stretchr/testify/require"
)

// TestInspectSnapshotRawModes preserves actual current metadata and raw-byte records.
//
// Example: inspection does not strip special source modes or normalize a byte name.
func TestInspectSnapshotRawModes(t *testing.T) {
	t.Parallel()
	root := modeFixtureRoot(t)
	handoff := modeFixtureRoot(t)
	name := "input\n"+string([]byte{0xff})+".go"
	data := []byte("package fixture\n")
	require.NoError(t, root.WriteFile(name, data, 0600))
	require.NoError(t, root.Chmod(name, fs.ModeSetgid | 0644))
	require.NoError(t, root.Symlink(name, "alias.go"))
	require.NoError(t, root.Mkdir("flagged", 0700))
	restoreModeFixture(t, root, "flagged")
	require.NoError(t, root.WriteFile("flagged/input.go", data, 0600))
	require.NoError(t, root.Chmod("flagged", fs.ModeSetgid | fs.ModeSticky | 0555))
	directoryBefore, err := root.Lstat("flagged")
	require.NoError(t, err)
	before, err := root.Lstat(name)
	require.NoError(t, err)
	records, err := InspectSnapshot(root, FullInputs)
	require.NoError(t, err)
	record := snapshotModeRecord(t, records, name)
	require.Equal(t, before.Mode(), record.Mode)
	require.Equal(t, []byte(name), record.Path)
	require.Equal(t, int64(len(data)), record.Size)
	digest := sha256.Sum256(data)
	require.Equal(t, hex.EncodeToString(digest[:]), record.SHA256)
	require.Equal(t, []byte(name), snapshotModeRecord(t, records, "alias.go").Link)
	captured, err := WriteSnapshotInputs(handoff, records)
	require.NoError(t, err)
	encoded, err := handoff.ReadFile(string(captured.Path))
	require.NoError(t, err)
	var decoded []SnapshotEntry
	require.NoError(t, json.NewDecoder(bytes.NewReader(encoded)).Decode(&decoded))
	require.Equal(t, records, decoded)
	after, err := root.Lstat(name)
	require.NoError(t, err)
	require.Equal(t, before.Mode(), after.Mode())
	require.True(t, os.SameFile(before, after))
	directoryAfter, err := root.Lstat("flagged")
	require.NoError(t, err)
	require.Equal(t, directoryBefore.Mode(), directoryAfter.Mode())
	require.Equal(t, directoryAfter.Mode(), snapshotModeRecord(t, records, "flagged").Mode)
	unchanged, err := root.ReadFile(name)
	require.NoError(t, err)
	require.Equal(t, data, unchanged)
}

// TestSharedCopyInspectionParity uses both modes without a second inventory policy.
//
// Example: ignored input survives full mode while only baseline domains survive baseline.
func TestSharedCopyInspectionParity(t *testing.T) {
	t.Parallel()
	for _, mode := range []SnapshotMode{FullInputs, ComparisonBaseline} {
		source := modeFixtureRoot(t)
		destination := modeFixtureRoot(t)
		require.NoError(t, source.MkdirAll("specs/a", 0700))
		require.NoError(t, source.MkdirAll(".binder-recovery-user", 0700))
		for _, path := range []string{"input.go", "ignored.aidl", "README.md", "specs/a/spec.yaml", ".binder-recovery-user/user.go"} {
			require.NoError(t, source.WriteFile(path, []byte("working input\n"), 0600))
		}
		copied, err := CopySnapshot(source, destination, mode)
		require.NoError(t, err)
		inspected, err := InspectSnapshot(destination, mode)
		require.NoError(t, err)
		require.Equal(t, copied, inspected)
	}
}

// TestSharedAliasKernelParentSemantics resolves dotdot after the real symlink target.
//
// Example: route -> deep/branch makes route/../input.go refer to deep/input.go.
func TestSharedAliasKernelParentSemantics(t *testing.T) {
	t.Parallel()
	source := modeFixtureRoot(t)
	destination := modeFixtureRoot(t)
	require.NoError(t, source.MkdirAll("deep/branch", 0700))
	require.NoError(t, source.WriteFile("deep/input.go", []byte("correct"), 0600))
	require.NoError(t, source.WriteFile("input.go", []byte("wrong"), 0600))
	require.NoError(t, source.Symlink("deep/branch", "route"))
	require.NoError(t, source.Symlink("route/../input.go", "alias.go"))
	_, err := CopySnapshot(source, destination, FullInputs)
	require.NoError(t, err)
	got, err := destination.ReadFile("alias.go")
	require.NoError(t, err)
	require.Equal(t, []byte("correct"), got)
	_, err = InspectSnapshot(source, FullInputs)
	require.NoError(t, err)
}

// TestSharedRecoveryAliasStopsBeforePayload rejects only the actual opaque target.
//
// Example: broken recovery payload is never probed through an ordinary directory alias.
func TestSharedRecoveryAliasStopsBeforePayload(t *testing.T) {
	t.Parallel()
	source := modeFixtureRoot(t)
	destination := modeFixtureRoot(t)
	scope, err := recovery.Standalone(source.Name(), "test-owned private fixture; no selected-index authority")
	require.NoError(t, err)
	custody, err := recovery.Declare(source.Name(), recovery.Declaration{Producer:"aidl", Path:"output.go", Action:recovery.Create}, scope)
	require.NoError(t, err)
	retained := custody.Retained()
	require.NoError(t, os.Symlink("missing", filepath.Join(retained, "broken-payload")))
	require.NoError(t, custody.Close())
	require.NoError(t, source.Symlink(filepath.Base(retained), "route"))
	require.NoError(t, source.Symlink("route/broken-payload", "alias.go"))
	_, err = CopySnapshot(source, destination, FullInputs)
	require.ErrorContains(t, err, "link target enters declared recovery subtree")
	_, err = InspectSnapshot(source, FullInputs)
	require.ErrorContains(t, err, "link target enters declared recovery subtree")
	_, err = destination.Lstat("alias.go")
	require.True(t, errors.Is(err, os.ErrNotExist))
	target, err := os.Readlink(filepath.Join(retained, "broken-payload"))
	require.NoError(t, err)
	require.Equal(t, "missing", target)
}

// TestSharedAliasInvalidTargets retains contextual failures without payload opening.
//
// Example: a trailing slash requires a directory and a self-link cannot loop forever.
func TestSharedAliasInvalidTargets(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"missing", "plain/", "../outside", "/outside", "alias.go"} {
		source := modeFixtureRoot(t)
		destination := modeFixtureRoot(t)
		require.NoError(t, source.WriteFile("plain", []byte("input"), 0600))
		require.NoError(t, source.Symlink(target, "alias.go"))
		_, err := CopySnapshot(source, destination, FullInputs)
		require.Error(t, err, target)
		_, err = InspectSnapshot(source, FullInputs)
		require.Error(t, err, target)
	}
}
