package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSubmoduleIndexPhasePrecedesActualCheckerBuild uses real retained repositories.
//
// Example: the full nested graph exists before C is built, no phantom prebuild history.
func TestSubmoduleIndexPhasePrecedesActualCheckerBuild(t *testing.T) {
	packageDirectory, err := os.Getwd()
	require.NoError(t,err)
	git, environment, directory := nativeNestedSubmoduleFixture(t)
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Root caller remains borrowed through both real phases and final settlement.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},modeFixtureRoot(t))
	require.NoError(t,err)
	// Root lease is never released by either child phase.
	t.Cleanup(func() { require.NoError(t,parent.Close()) })
	objects, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Retain actual root batch until child graph resources settle.
	t.Cleanup(func() { if err := objects.Close(); err != nil { t.Logf("phase root batch reap: %v",err) } })
	source, err := os.OpenRoot(directory)
	require.NoError(t,err)
	// Source root is owned by fixture, borrowed by the actual forest.
	t.Cleanup(func() { require.NoError(t,source.Close()) })
	forest, err := CaptureSubmoduleIndexes(context.Background(),objects,source)
	require.NoError(t,err)
	// Both phases share these exact owned child sessions; settle on assertion failure.
	t.Cleanup(func() { if err := forest.Close(); err != nil { t.Logf("phase forest reap: %v",err) } })
	require.Len(t,forest.Children,1)
	child := forest.Children[0]
	require.Len(t,child.Children,1)
	nested := child.Children[0]
	require.NoError(t,forest.Validate())
	require.Error(t,forest.ValidateOwners())
	for _, node := range []*SubmoduleNode{child,nested} {
		require.True(t,node.Record.Initialized)
		_, err := node.handoff.Lstat("owner-candidates.json")
		require.True(t,os.IsNotExist(err))
		_, err = node.handoff.Lstat("owners")
		require.True(t,os.IsNotExist(err))
		require.Empty(t,node.Owners.Blobs)
	}
	childGeneration, nestedGeneration := child.Index.Frozen().GenerationSHA256,nested.Index.Frozen().GenerationSHA256
	childObjects, nestedObjects := child.Objects,nested.Objects
	// Build REAL canonical C only NOW. Test cwd changes do not change held native
	// Git directories; production phase APIs never chdir the surrounding process.
	t.Chdir(packageDirectory)
	checker := buildActualOwnerCheckerFixture(t)
	t.Chdir(directory)
	checkerCaller, err := CaptureNativeCaller(checker,environment)
	require.NoError(t,err)
	// Close only the actual checker caller, after its phase has completed.
	t.Cleanup(func() { require.NoError(t,checkerCaller.Close()) })
	command := NativeGoCommand{Caller:checkerCaller,Argv0:checker,Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}
	require.NoError(t,forest.CaptureOwners(context.Background(),command))
	require.NoError(t,forest.ValidateOwners())
	require.Same(t,childObjects,child.Objects)
	require.Same(t,nestedObjects,nested.Objects)
	require.Equal(t,childGeneration,child.Index.Frozen().GenerationSHA256)
	require.Equal(t,nestedGeneration,nested.Index.Frozen().GenerationSHA256)
	for _, node := range []*SubmoduleNode{child,nested} {
		require.NotEmpty(t,node.Owners.Blobs)
		require.Equal(t,node.Objects.Entries(),node.Owners.Metadata)
	}
	// Completed collection cannot be retried into the same EXCL records, nor does
	// this precondition error destroy already completed retained inputs.
	require.Error(t,forest.CaptureOwners(context.Background(),command))
	require.NoError(t,forest.ValidateOwners())
	require.NoError(t,forest.Close())
	require.NoError(t,parent.Validate())
}

// TestSubmoduleOwnerPhaseFailureClosesOnlyOwnedForest preserves real error custody.
//
// Example: invalid actual checker inputs are errors, never a successful fake selector.
func TestSubmoduleOwnerPhaseFailureClosesOnlyOwnedForest(t *testing.T) {
	git, environment, directory := nativeNestedSubmoduleFixture(t)
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Root native caller remains independent of failed child owner completion.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},modeFixtureRoot(t))
	require.NoError(t,err)
	// Root selected-index lease is borrowed by forest, not released on its error.
	t.Cleanup(func() { require.NoError(t,parent.Close()) })
	objects, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Settle actual root batch after the failed owned descendants are reaped.
	t.Cleanup(func() { if err := objects.Close(); err != nil { t.Logf("failed-owner root reap: %v",err) } })
	source, err := os.OpenRoot(directory)
	require.NoError(t,err)
	// Source is an actual borrowed handle, not an owner-success receipt.
	t.Cleanup(func() { require.NoError(t,source.Close()) })
	forest, err := CaptureSubmoduleIndexes(context.Background(),objects,source)
	require.NoError(t,err)
	// Closing again is safe after the failure path itself settles owned children.
	t.Cleanup(func() { if err := forest.Close(); err != nil { t.Logf("failed-owner forest reap: %v",err) } })
	child := forest.Children[0]
	childIndex := child.Index.SelectedIndexPath()
	privateHandoff := child.handoff.Name()
	require.Error(t,forest.CaptureOwners(context.Background(),NativeGoCommand{}))
	require.Error(t,forest.Validate())
	require.Error(t,forest.ValidateOwners())
	require.NoError(t,parent.Validate())
	_, err = os.Stat(childIndex+".lock")
	require.True(t,os.IsNotExist(err))
	// Keep actual raw/candidate evidence; no recursive cleanup invented on failure.
	_, err = os.Stat(filepath.Join(privateHandoff,"raw-index","index"))
	require.NoError(t,err)
	_, err = os.Stat(filepath.Join(privateHandoff,"owner-candidates.json"))
	require.NoError(t,err)
}
