package bootstrap

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/recovery"
	"github.com/stretchr/testify/require"
)

// TestProjectedBaselineLinkMetadataParity preserves valid links to omitted inputs.
// This is the actual copy/writer/inspector lifecycle, not a fake materialization.
//
// Example: baseline keeps alias.go while its non-Go target and route are projected out.
func TestProjectedBaselineLinkMetadataParity(t *testing.T) {
	t.Parallel()
	for _, indirect := range []bool{false, true} {
		source := modeFixtureRoot(t)
		snapshot := modeFixtureRoot(t)
		baseline := modeFixtureRoot(t)
		require.NoError(t, source.Mkdir("data", 0700))
		payload := "payload\n"+string([]byte{0xff})+".txt"
		target := "data/"+payload
		require.NoError(t, source.WriteFile(target, []byte("package fixture\n"), 0600))
		if indirect {
			require.NoError(t, source.Symlink("data", "route"))
			target = "route/"+payload
		}
		require.NoError(t, source.Symlink(target, "alias.go"))
		_, err := CopySnapshot(source, snapshot, FullInputs)
		require.NoError(t, err)
		_, err = InspectSnapshot(snapshot, FullInputs)
		require.NoError(t, err)
		before, err := CopySnapshot(snapshot, baseline, ComparisonBaseline)
		require.NoError(t, err)
		_, err = baseline.Lstat("data/"+payload)
		require.True(t, errors.Is(err, os.ErrNotExist))
		if indirect {
			_, err = baseline.Lstat("route")
			require.True(t, errors.Is(err, os.ErrNotExist))
		}
		captured, err := WriteSnapshotInputs(baseline, before)
		require.NoError(t, err)
		_, err = baseline.Lstat(string(captured.Path))
		require.NoError(t, err)
		after, err := InspectSnapshot(baseline, ComparisonBaseline)
		require.NoError(t, err)
		require.Equal(t, before, after)
		require.Equal(t, []byte(target), snapshotModeRecord(t, after, "alias.go").Link)
		_, err = InspectSnapshot(baseline, FullInputs)
		require.Error(t, err, "full input inspection must not silently admit a broken input")
		unchanged, err := source.ReadFile("data/"+payload)
		require.NoError(t, err)
		require.Equal(t, []byte("package fixture\n"), unchanged)
	}
}

// TestProjectedBaselineKeepsSourceTargetRefusals distinguishes data from input admission.
//
// Example: baseline COPY still refuses original broken/escaping/non-directory targets.
func TestProjectedBaselineKeepsSourceTargetRefusals(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"missing", "../outside", "/outside", "plain/", "alias.go"} {
		source := modeFixtureRoot(t)
		baseline := modeFixtureRoot(t)
		require.NoError(t, source.WriteFile("plain", []byte("input"), 0600))
		require.NoError(t, source.Symlink(target, "alias.go"))
		_, err := CopySnapshot(source, baseline, ComparisonBaseline)
		require.Error(t, err, target)
		_, err = InspectSnapshot(source, FullInputs)
		require.Error(t, err, target)
	}
	absolute := modeFixtureRoot(t)
	require.NoError(t, absolute.Symlink("/outside", "alias.go"))
	_, err := InspectSnapshot(absolute, ComparisonBaseline)
	require.Error(t, err, "projection metadata still rejects absolute target text")
}

// TestProjectedBaselineRecoveryMetadataNeverReadsPayload preserves opaque-root policy.
// A projected link description is data, not permission to inspect or execute its target.
//
// Example: both copy modes/full inspection stop before a real broken retained payload.
func TestProjectedBaselineRecoveryMetadataNeverReadsPayload(t *testing.T) {
	t.Parallel()
	source := modeFixtureRoot(t)
	scope, err := recovery.Standalone(source.Name(), "test-owned private root; no selected-index authority")
	require.NoError(t, err)
	custody, err := recovery.Declare(source.Name(), recovery.Declaration{Producer:"aidl", Path:"output.go", Action:recovery.Create}, scope)
	require.NoError(t, err)
	retained := custody.Retained()
	require.NoError(t, os.Symlink("missing", filepath.Join(retained, "broken-payload")))
	require.NoError(t, custody.Close())
	target := filepath.Base(retained)+"/broken-payload"
	require.NoError(t, source.Symlink(target, "alias.go"))
	for _, mode := range []SnapshotMode{FullInputs, ComparisonBaseline} {
		_, err := CopySnapshot(source, modeFixtureRoot(t), mode)
		require.ErrorContains(t, err, "link target enters declared recovery subtree")
	}
	_, err = InspectSnapshot(source, FullInputs)
	require.ErrorContains(t, err, "link target enters declared recovery subtree")
	records, err := InspectSnapshot(source, ComparisonBaseline)
	require.NoError(t, err)
	require.Equal(t, []byte(target), snapshotModeRecord(t, records, "alias.go").Link)
	for _, record := range records {
		require.False(t, strings.HasPrefix(string(record.Path), filepath.Base(retained)+string(filepath.Separator)))
		require.NotEqual(t, filepath.Base(retained), string(record.Path))
	}
	original, err := os.Readlink(filepath.Join(retained, "broken-payload"))
	require.NoError(t, err)
	require.Equal(t, "missing", original)
}
