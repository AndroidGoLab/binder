package bootstrap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// nativeSparseFixture creates a REAL native sparse index with nested omitted paths.
// All Git commands below are fixture SOURCE ONLY until authorized verification.
//
// Example: hidden tree content must come from frozen exact object IDs, not disk.
func nativeSparseFixture(t *testing.T) (string, []string) {
	t.Helper()
	git, environment := nativeGitFixture(t)
	for _, name := range []string{"keep/kept.go","hidden/leaf.go","hidden/nested/child.go"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(name),0700))
		require.NoError(t, os.WriteFile(name,[]byte("package fixture\n"),0600))
	}
	commands := [][]string{
		{"add","."},
		{"-c","user.name=Fixture","-c","user.email=fixture@example.invalid","-c","commit.gpgSign=false","-c","core.hooksPath=/dev/null","commit","--quiet","-m","fixture"},
		{"sparse-checkout","init","--cone","--sparse-index"},
		{"sparse-checkout","set","keep"},
	}
	for _, arguments := range commands {
		command := exec.Command(git,arguments...)
		command.Env = environment
		output, err := command.CombinedOutput()
		require.NoError(t, err, string(output))
	}
	return git, environment
}

// TestCaptureParentSparseSameGeneration persists real trees and inherited flags.
//
// Example: changing original index AFTER capture cannot refresh frozen membership.
func TestCaptureParentSparseSameGeneration(t *testing.T) {
	git, environment := nativeSparseFixture(t)
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t, err)
	// Keep real caller resources alive through both raw and object consumers.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	handoff := modeFixtureRoot(t)
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},handoff)
	require.NoError(t, err)
	// This actual selected-index lease belongs to the parent, not object Close.
	t.Cleanup(func() { require.NoError(t, parent.Close()) })
	frozen := parent.Frozen()
	var sparse SemanticEntry
	for _, entry := range frozen.Entries { if entry.Mode == "040000" { sparse = entry; break } }
	require.NotEmpty(t,sparse.OID)
	original, err := os.ReadFile(parent.SelectedIndexPath())
	require.NoError(t,err)
	// Deliberately simulate a writer IGNORING the cooperating lock in this fixture.
	// The capture still MUST NOT re-extract this replacement generation.
	require.NoError(t,os.WriteFile(parent.SelectedIndexPath(),[]byte("not another admitted index"),0600))
	objects, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Settle the actual object batch even if a later membership assertion fails.
	t.Cleanup(func() { if err := objects.Close(); err != nil { t.Logf("fixture sparse batch reap: %v",err) } })
	entries := objects.Entries()
	require.Len(t,entries,3)
	require.NotEmpty(t,objects.Trees())
	for _, entry := range entries {
		require.NotEqual(t,"040000",entry.Mode)
		if string(entry.Path) == "hidden/leaf.go" || string(entry.Path) == "hidden/nested/child.go" {
			require.Equal(t,sparse.RawFlags,entry.RawFlags)
			require.Equal(t,sparse.ExtendedFlags,entry.ExtendedFlags)
			require.Equal(t,sparse.Stage,entry.Stage)
		}
	}
	for _, record := range objects.Trees() {
		data, err := os.ReadFile(filepath.Join(handoff.Name(),string(record.Path)))
		require.NoError(t,err)
		require.Equal(t,int64(len(data)),record.Size)
		sum := sha256.Sum256(data)
		require.Equal(t,hex.EncodeToString(sum[:]),record.SHA256)
	}
	require.NoError(t,objects.Close())
	require.NoError(t,parent.Validate())
	// Restore only this fixture's deliberately overwritten index before releasing.
	require.NoError(t,os.WriteFile(parent.SelectedIndexPath(),original,0600))
}

// TestCaptureParentSparseRejectsClosedLease requires real retained parent custody.
//
// Example: frozen digest bytes do not authorize launching another object reader.
func TestCaptureParentSparseRejectsClosedLease(t *testing.T) {
	git, environment := nativeGitFixture(t)
	require.NoError(t,os.WriteFile(filepath.Join(".git","index"),indexFixture(0,0),0600))
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Release only this fixture's captured native caller.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},modeFixtureRoot(t))
	require.NoError(t,err)
	require.NoError(t,parent.Close())
	_, err = CaptureParentSparse(context.Background(),parent)
	require.Error(t,err)
}

// TestParentObjectReadRequiresStillHeldLease does not elevate frozen data to custody.
//
// Example: sparse completion cannot authorize blob reads after parent lease release.
func TestParentObjectReadRequiresStillHeldLease(t *testing.T) {
	git, environment := nativeGitFixture(t)
	require.NoError(t,os.WriteFile(filepath.Join(".git","index"),indexFixture(0,0),0600))
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Keep this fixture's native caller until actual object Close completes.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},modeFixtureRoot(t))
	require.NoError(t,err)
	objects, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Retain failure-path settlement before any explicit parent-custody assertion.
	t.Cleanup(func() { if err := objects.Close(); err != nil { t.Logf("fixture retained batch reap: %v",err) } })
	require.NoError(t,parent.Close())
	_, err = objects.Read(parent.Frozen().Entries[0].OID)
	require.Error(t,err)
	require.NoError(t,objects.Close())
}

// TestParentSparseMandatoryExtensions never silently drops unknown semantics.
//
// Example: optional cache extensions and supported empty sdir marker are distinct.
func TestParentSparseMandatoryExtensions(t *testing.T) {
	require.NoError(t,validateParentExtensions(RawIndex{Extensions:map[string][]byte{"TREE":{1,2},"sdir":{}}}))
	require.Error(t,validateParentExtensions(RawIndex{Extensions:map[string][]byte{"sdir":{1}}}))
	require.Error(t,validateParentExtensions(RawIndex{Extensions:map[string][]byte{"new!":{}}}))
}
