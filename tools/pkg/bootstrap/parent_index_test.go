package bootstrap

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// nativeGitFixture makes only an owned repository and explicit test environment.
// Not parallel: the actual capture must inherit the fixture's real cwd.
//
// Example: fixture setup strips external Git selection, not product caller values.
func nativeGitFixture(t *testing.T) (string, []string) {
	t.Helper()
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	var environment []string
	for _, value := range os.Environ() {
		if strings.HasPrefix(value, "GIT_") { continue }
		environment = append(environment, value)
	}
	repository := t.TempDir()
	command := exec.Command(git, "init", "--quiet", "--object-format=sha1", repository)
	command.Env = environment
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
	t.Chdir(repository)
	return git, environment
}

// TestCaptureParentIndexFirstNativeSelection freezes the real first getenv value.
//
// Example: a later duplicate index setting cannot redirect native Git or its lease.
func TestCaptureParentIndexFirstNativeSelection(t *testing.T) {
	git, environment := nativeGitFixture(t)
	selected := filepath.Join(t.TempDir(), "selected\n")
	original := indexFixture(0, 0x2000)
	require.NoError(t, os.WriteFile(selected, original, 0600))
	environment = append(environment, "GIT_INDEX_FILE="+selected, "GIT_INDEX_FILE=/not-selected")
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Keep native caller directory through capture/lease release.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	handoff := modeFixtureRoot(t)
	capture, err := CaptureParentIndex(context.Background(), NativeGoCommand{Caller:caller, Argv0:"git", Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, handoff)
	require.NoError(t, err)
	require.NoError(t, capture.Validate())
	require.Equal(t, selected, capture.SelectedIndexPath())
	require.Equal(t, uint16(0x2000), capture.Frozen().Entries[0].ExtendedFlags)
	require.Equal(t, capture.Frozen().Device, capture.Context().IndexDevice)
	privateBytes, err := handoff.ReadFile("raw-index/index")
	require.NoError(t, err)
	require.Equal(t, original, privateBytes)
	unchanged, err := os.ReadFile(selected)
	require.NoError(t, err)
	require.Equal(t, original, unchanged)
	require.NoError(t, capture.Close())
	require.NoError(t, capture.Close())
	_, err = os.Stat(selected+".lock")
	require.True(t, os.IsNotExist(err))
	require.Error(t, capture.Validate())
}

// TestCaptureParentIndexNativeAlias reconciles Git's reported alias with its lock target.
//
// Example: relative final index symlink remains selected, not guessed gitDir/index.
func TestCaptureParentIndexNativeAlias(t *testing.T) {
	git, environment := nativeGitFixture(t)
	require.NoError(t, os.Mkdir("data", 0700))
	require.NoError(t, os.WriteFile("data/selected", indexFixture(0, 0), 0600))
	require.NoError(t, os.Symlink("data/selected", "selected.alias"))
	environment = append(environment, "GIT_INDEX_FILE=selected.alias")
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release only this fixture's caller capture.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	capture, err := CaptureParentIndex(context.Background(), NativeGoCommand{Caller:caller, Argv0:"git", Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, modeFixtureRoot(t))
	require.NoError(t, err)
	// Close the actual selected-index lease, not just its frozen metadata.
	t.Cleanup(func() { require.NoError(t, capture.Close()) })
	require.Equal(t, filepath.Join(caller.PhysicalCWD(), "data", "selected"), capture.SelectedIndexPath())
	require.NoError(t, capture.Validate())
}

// TestCaptureParentIndexFailurePreservesForeignLock checks original-metadata ownership.
//
// Example: a foreign lock is neither stolen nor silently removed after failed capture.
func TestCaptureParentIndexFailurePreservesForeignLock(t *testing.T) {
	git, environment := nativeGitFixture(t)
	selected := filepath.Join(t.TempDir(), "selected")
	require.NoError(t, os.WriteFile(selected, indexFixture(0, 0), 0600))
	require.NoError(t, os.WriteFile(selected+".lock", []byte("foreign"), 0600))
	environment = append(environment, "GIT_INDEX_FILE="+selected)
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release this fixture's caller descriptor only.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	_, err = CaptureParentIndex(context.Background(), NativeGoCommand{Caller:caller, Argv0:"git", Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, modeFixtureRoot(t))
	require.Error(t, err)
	foreign, err := os.ReadFile(selected+".lock")
	require.NoError(t, err)
	require.Equal(t, []byte("foreign"), foreign)
}

// TestCaptureParentIndexNativeSplit retains the real native shared-index dependency.
//
// Example: merged semantic entries and both raw views come from that one capture.
func TestCaptureParentIndexNativeSplit(t *testing.T) {
	git, environment := nativeGitFixture(t)
	require.NoError(t, os.WriteFile("input.go", []byte("package fixture\n"), 0600))
	add := exec.Command(git, "add", "input.go")
	add.Env = environment
	output, err := add.CombinedOutput()
	require.NoError(t, err, string(output))
	split := exec.Command(git, "update-index", "--split-index")
	split.Env = environment
	output, err = split.CombinedOutput()
	require.NoError(t, err, string(output))
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release only the fixture's native caller capture.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	capture, err := CaptureParentIndex(context.Background(), NativeGoCommand{Caller:caller, Argv0:"git", Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, modeFixtureRoot(t))
	require.NoError(t, err)
	// Keep the actual selected-index lease until all raw assertions finish.
	t.Cleanup(func() { require.NoError(t, capture.Close()) })
	frozen := capture.Frozen()
	require.NotEmpty(t, frozen.View.SharedOID)
	require.NotNil(t, frozen.SharedView)
	require.Len(t, frozen.Files, 2)
	require.Len(t, frozen.Entries, 1)
	require.Equal(t, []byte("input.go"), frozen.Entries[0].Path)
	require.NoError(t, capture.Validate())
}

// TestCaptureParentIndexBadChecksumReleasesOwnLease preserves partial evidence.
//
// Example: invalid native bytes do not leave an owned original index.lock behind.
func TestCaptureParentIndexBadChecksumReleasesOwnLease(t *testing.T) {
	git, environment := nativeGitFixture(t)
	selected := filepath.Join(t.TempDir(), "selected")
	bad := indexFixture(0, 0)
	bad[len(bad)-1] ^= 1
	require.NoError(t, os.WriteFile(selected, bad, 0600))
	environment = append(environment, "GIT_INDEX_FILE="+selected)
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release only this failed-capture fixture's native cwd.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	_, err = CaptureParentIndex(context.Background(), NativeGoCommand{Caller:caller, Argv0:"git", Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, modeFixtureRoot(t))
	require.Error(t, err)
	_, err = os.Stat(selected+".lock")
	require.True(t, os.IsNotExist(err))
	original, err := os.ReadFile(selected)
	require.NoError(t, err)
	require.Equal(t, bad, original)
}

// TestCaptureParentIndexNestedCWD binds Git prefix to actual held native cwd.
//
// Example: changing ordinary process cwd later does not change the query context.
func TestCaptureParentIndexNestedCWD(t *testing.T) {
	git, environment := nativeGitFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(".git", "index"), indexFixture(0, 0), 0600))
	require.NoError(t, os.MkdirAll(filepath.Join("nested", "caller"), 0700))
	t.Chdir(filepath.Join("nested", "caller"))
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release only the actual captured cwd/program resources.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	t.Chdir(filepath.Join("..", ".."))
	capture, err := CaptureParentIndex(context.Background(), NativeGoCommand{Caller:caller, Argv0:"git", Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, modeFixtureRoot(t))
	require.NoError(t, err)
	// Release this fixture's actual cooperating selected-index lease.
	t.Cleanup(func() { require.NoError(t, capture.Close()) })
	require.Equal(t, []byte("nested/caller/"), capture.Context().Prefix)
	require.NoError(t, capture.Validate())
}

// TestNativeSelectedIndexFirstEmptyRejects guards against last-wins/fallback.
//
// Example: a later nonempty duplicate does not authorize locking any index file.
func TestNativeSelectedIndexFirstEmptyRejects(t *testing.T) {
	directory := t.TempDir()
	index := filepath.Join(directory, "index")
	require.NoError(t, os.WriteFile(index, indexFixture(0, 0), 0600))
	_, err := AcquireDiscoveredIndex([]string{"GIT_INDEX_FILE=", "GIT_INDEX_FILE="+index}, directory, OriginalGitContext{GitDir:[]byte(directory), IndexPath:[]byte(index)})
	require.Error(t, err)
	_, err = os.Stat(index+".lock")
	require.True(t, os.IsNotExist(err))
}

// TestCaptureParentIndexHandoffCoexistsAndNeverRecaptures retains separate audits.
//
// Example: raw-index exclusive creation cannot silently overwrite a prior freeze.
func TestCaptureParentIndexHandoffCoexistsAndNeverRecaptures(t *testing.T) {
	git, environment := nativeGitFixture(t)
	selected := filepath.Join(t.TempDir(), "selected")
	raw := indexFixture(0, 0)
	require.NoError(t, os.WriteFile(selected, raw, 0600))
	environment = append(environment, "GIT_INDEX_FILE="+selected)
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Retain this fixture's native caller until both independent capture attempts finish.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	handoff := modeFixtureRoot(t)
	audit := filepath.Join(handoff.Name(), "prebuild-audit")
	require.NoError(t, os.WriteFile(audit, []byte("separate immutable audit"), 0600))
	command := NativeGoCommand{Caller:caller, Argv0:"git", Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}
	capture, err := CaptureParentIndex(context.Background(), command, handoff)
	require.NoError(t, err)
	require.NoError(t, capture.Close())
	_, err = CaptureParentIndex(context.Background(), command, handoff)
	require.Error(t, err)
	frozen, err := os.ReadFile(filepath.Join(handoff.Name(), "raw-index", "index"))
	require.NoError(t, err)
	require.Equal(t, raw, frozen)
	preserved, err := os.ReadFile(audit)
	require.NoError(t, err)
	require.Equal(t, []byte("separate immutable audit"), preserved)
	_, err = os.Stat(selected+".lock")
	require.True(t, os.IsNotExist(err))
}
