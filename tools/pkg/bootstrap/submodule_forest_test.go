package bootstrap

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// runSubmoduleFixtureGit executes only REAL Git when Main later authorizes tests.
// The local-file transport opt-in below belongs ONLY to fixture setup, not runtime.
//
// Example: no fake executable, preset manifest or mocked child index supplies evidence.
func runSubmoduleFixtureGit(t *testing.T,git string,environment []string,directory string,args ...string) {
	t.Helper()
	command := exec.Command(git,args...)
	command.Env = environment
	command.Dir = directory
	output, err := command.CombinedOutput()
	require.NoError(t,err,string(output))
}

// commitSubmoduleFixture records only a private fixture repository without hooks/signing.
//
// Example: a gitlink commit identity exists but never instructs runtime checkout.
func commitSubmoduleFixture(t *testing.T,git string,environment []string,directory string) {
	t.Helper()
	runSubmoduleFixtureGit(t,git,environment,directory,"add",".")
	runSubmoduleFixtureGit(t,git,environment,directory,"-c","user.name=Fixture","-c","user.email=fixture@example.invalid","-c","commit.gpgSign=false","-c","core.hooksPath=/dev/null","commit","--quiet","-m","fixture")
}

// nativeNestedSubmoduleFixture creates actual initialized nested private repositories.
// SOURCE ONLY: init/add/update here have NOT run and are not production operations.
//
// Example: nested child Git directories differ from the root alternate selected index.
func nativeNestedSubmoduleFixture(t *testing.T) (string,[]string,string) {
	t.Helper()
	git, environment := nativeGitFixture(t)
	root, err := os.Getwd()
	require.NoError(t,err)
	inner, outer := t.TempDir(),t.TempDir()
	for _, repository := range []string{inner,outer} {
		runSubmoduleFixtureGit(t,git,environment,repository,"init","--quiet")
		require.NoError(t,os.WriteFile(filepath.Join(repository,"owner.go"),[]byte("package fixture\n"),0600))
		commitSubmoduleFixture(t,git,environment,repository)
	}
	runSubmoduleFixtureGit(t,git,environment,outer,"-c","protocol.file.allow=always","submodule","add","--quiet",inner,"nested")
	commitSubmoduleFixture(t,git,environment,outer)
	runSubmoduleFixtureGit(t,git,environment,root,"-c","protocol.file.allow=always","submodule","add","--quiet",outer,"child")
	runSubmoduleFixtureGit(t,git,environment,root,"-c","protocol.file.allow=always","submodule","update","--init","--recursive","--quiet")
	return git,environment,root
}

// TestCaptureSubmoduleForestActualNestedDirtyIndexes binds real child contexts.
//
// Example: parent GIT_INDEX_FILE is stripped by explicit native submodule semantics.
func TestCaptureSubmoduleForestActualNestedDirtyIndexes(t *testing.T) {
	checker := buildActualOwnerCheckerFixture(t)
	git, environment, directory := nativeNestedSubmoduleFixture(t)
	// Preserve current dirty source separately from indexed owner bytes.
	require.NoError(t,os.WriteFile(filepath.Join("child","owner.go"),[]byte("package unstaged_dirty\n"),0600))
	require.NoError(t,os.WriteFile(filepath.Join("child","staged.go"),[]byte("package staged_dirty\n"),0600))
	runSubmoduleFixtureGit(t,git,environment,filepath.Join(directory,"child"),"add","staged.go")
	index, err := os.ReadFile(filepath.Join(directory,".git","index"))
	require.NoError(t,err)
	alternate := filepath.Join(t.TempDir(),"parent-alternate-index")
	require.NoError(t,os.WriteFile(alternate,index,0600))
	environment = append(environment,"GIT_INDEX_FILE="+alternate,"GIT_INDEX_FILE=/not-selected","GIT_CONFIG_COUNT=1","GIT_CONFIG_KEY_0=core.quotePath","GIT_CONFIG_VALUE_0=false")
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Root caller remains borrowed until forest, objects and root lease settle.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	checkerCaller, err := CaptureNativeCaller(checker,environment)
	require.NoError(t,err)
	// The actual compiled C receives its own held cwd/raw environment.
	t.Cleanup(func() { require.NoError(t,checkerCaller.Close()) })
	handoff := modeFixtureRoot(t)
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},handoff)
	require.NoError(t,err)
	// Root lease is never owned/released by the child forest.
	t.Cleanup(func() { require.NoError(t,parent.Close()) })
	objects, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Settle the actual root batch on any failure after this point.
	t.Cleanup(func() { if err := objects.Close(); err != nil { t.Logf("root fixture batch reap: %v",err) } })
	source, err := os.OpenRoot(directory)
	require.NoError(t,err)
	// Source is an actual borrowed root, never a path-derived permission token.
	t.Cleanup(func() { require.NoError(t,source.Close()) })
	forest, err := CaptureSubmoduleForest(context.Background(),objects,source,NativeGoCommand{Caller:checkerCaller,Argv0:checker,Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}})
	require.NoError(t,err)
	// Settle the actual owned tree before closing any borrowed parent handles.
	t.Cleanup(func() { if err := forest.Close(); err != nil { t.Logf("forest fixture reap: %v",err) } })
	require.Len(t,forest.Children,1)
	child := forest.Children[0]
	require.True(t,child.Record.Initialized)
	require.Equal(t,[]byte("child"),child.Record.Path)
	require.Equal(t,[]byte("submodules/0"),child.Record.Handoff)
	require.NotEqual(t,parent.SelectedIndexPath(),child.Index.SelectedIndexPath())
	require.NotEmpty(t,child.Owners.Blobs)
	found := false
	for _, entry := range child.Objects.Entries() { if string(entry.Path) == "staged.go" { found = true } }
	require.True(t,found)
	current, err := child.source.ReadFile("owner.go")
	require.NoError(t,err)
	require.Equal(t,[]byte("package unstaged_dirty\n"),current)
	require.Len(t,child.Children,1)
	require.Equal(t,[]byte("nested"),child.Children[0].Record.Path)
	require.NotEqual(t,child.Index.SelectedIndexPath(),child.Children[0].Index.SelectedIndexPath())
	require.NoError(t,forest.Validate())
	childIndex, nestedIndex := child.Index.SelectedIndexPath(),child.Children[0].Index.SelectedIndexPath()
	require.NoError(t,forest.Close())
	for _, path := range []string{childIndex,nestedIndex} { _, err := os.Stat(path+".lock"); require.True(t,os.IsNotExist(err)) }
	require.NoError(t,parent.Validate())
	require.NoError(t,objects.Close())
}

// TestSubmoduleForestMissingChildFailsAndReleasesOwnedMetadata has no empty fallback.
//
// Example: absence of actual initialized child state never creates a success receipt.
func TestSubmoduleForestMissingChildFailsAndReleasesOwnedMetadata(t *testing.T) {
	checker := buildActualOwnerCheckerFixture(t)
	git, environment, directory := nativeNestedSubmoduleFixture(t)
	require.NoError(t,os.Remove(filepath.Join(directory,"child","nested",".git")))
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Keep root caller resources alive through failure settlement.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	checkerCaller, err := CaptureNativeCaller(checker,environment)
	require.NoError(t,err)
	// Close the actual supplied compiled checker caller, not its binary/data.
	t.Cleanup(func() { require.NoError(t,checkerCaller.Close()) })
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},modeFixtureRoot(t))
	require.NoError(t,err)
	// Root lease remains parent-owned on child failure.
	t.Cleanup(func() { require.NoError(t,parent.Close()) })
	objects, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Settle actual root process even when a failure-path assertion fails.
	t.Cleanup(func() { if err := objects.Close(); err != nil { t.Logf("failed tree root reap: %v",err) } })
	source, err := os.OpenRoot(directory)
	require.NoError(t,err)
	// Borrowed source root is closed by fixture owner, never forest failure cleanup.
	t.Cleanup(func() { require.NoError(t,source.Close()) })
	forest, err := CaptureSubmoduleForest(context.Background(),objects,source,NativeGoCommand{Caller:checkerCaller,Argv0:checker,Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}})
	require.Error(t,err)
	require.Nil(t,forest)
	require.NoError(t,parent.Validate())
	// Actual child Git metadata remains and its OWN acquired lock was released.
	childMetadata, err := os.ReadFile(filepath.Join(directory,"child",".git"))
	require.NoError(t,err)
	require.NotEmpty(t,childMetadata)
	lookup := exec.Command(git,"-C",filepath.Join(directory,"child"),"rev-parse","--path-format=absolute","--git-path","index")
	lookup.Env = environment
	selected, err := lookup.Output()
	require.NoError(t,err)
	childIndex, err := metadataLine(selected)
	require.NoError(t,err)
	_, err = os.Stat(childIndex+".lock")
	require.True(t,os.IsNotExist(err))
	require.NoError(t,objects.Close())
}
