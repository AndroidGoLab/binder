package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNativeSubmoduleEnvironmentUsesExplicitGitTransition preserves actual channels.
//
// Example: parent alternate index/GitDir never silently becomes the child's selection.
func TestNativeSubmoduleEnvironmentUsesExplicitGitTransition(t *testing.T) {
	local, err := parseLocalRepositoryEnvironment([]byte("GIT_DIR\nGIT_INDEX_FILE\nGIT_WORK_TREE\nGIT_COMMON_DIR\nGIT_CONFIG\nGIT_CONFIG_PARAMETERS\nGIT_CONFIG_COUNT\n"))
	require.NoError(t,err)
	original := []string{"GIT_INDEX_FILE=first","GIT_INDEX_FILE=second","GIT_DIR=/parent","GIT_WORK_TREE=/parent-tree","GIT_COMMON_DIR=/parent-common","GIT_CONFIG=/parent-config","GIT_CONFIG_PARAMETERS=raw\xff\n","GIT_CONFIG_COUNT=1","GIT_CONFIG_KEY_0=core.quotePath","GIT_CONFIG_VALUE_0=false","HOME=","PATH=/first","PATH=/second","OTHER=raw\xff\n"}
	derived := nativeSubmoduleEnvironment(original,local)
	require.Equal(t,[]string{"GIT_DIR=.git","GIT_CONFIG_PARAMETERS=raw\xff\n","GIT_CONFIG_COUNT=1","GIT_CONFIG_KEY_0=core.quotePath","GIT_CONFIG_VALUE_0=false","HOME=","PATH=/first","PATH=/second","OTHER=raw\xff\n"},derived)
	require.Equal(t,"GIT_INDEX_FILE=first",original[0])
	for _, malformed := range [][]byte{nil,[]byte("GIT_DIR\n"),[]byte("GIT_DIR\nGIT_INDEX_FILE"),[]byte("GIT_DIR\nGIT_INDEX_FILE\nGIT_DIR\n"),[]byte("GIT_DIR\nGIT_INDEX_FILE\nEVIL=1\n")} {
		_, err := parseLocalRepositoryEnvironment(malformed)
		require.Error(t,err)
	}
}

// TestOpenSubmoduleDirectoryUsesSameProtectedResolver preserves actual aliases.
//
// Example: alias/../child is resolved by held directories, not lexical Join cleaning.
func TestOpenSubmoduleDirectoryUsesSameProtectedResolver(t *testing.T) {
	root := modeFixtureRoot(t)
	require.NoError(t,root.Mkdir("real",0700))
	require.NoError(t,root.Mkdir("child",0700))
	require.NoError(t,root.Symlink("real","alias"))
	child, err := openSubmoduleDirectory(root,"alias/../child")
	require.NoError(t,err)
	// Close the ACTUAL independently owned pinned child directory.
	t.Cleanup(func() { require.NoError(t,child.Close()) })
	actual, err := child.Stat(".")
	require.NoError(t,err)
	expected, err := root.Stat("child")
	require.NoError(t,err)
	require.True(t,os.SameFile(actual,expected))
	_, err = openSubmoduleDirectory(root,"alias/..")
	require.Error(t,err)
}

// TestNativeSubmoduleCallerRequiresInitializedGitMetadata never adopts parent repo.
//
// Example: an empty child directory is not a successful empty submodule checkout.
func TestNativeSubmoduleCallerRequiresInitializedGitMetadata(t *testing.T) {
	git, environment := nativeGitFixture(t)
	require.NoError(t,os.WriteFile(filepath.Join(".git","index"),indexFixture(0,0),0600))
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Keep real native caller until the exact parent capture is released.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},modeFixtureRoot(t))
	require.NoError(t,err)
	// Release only the actual original cooperating selected-index lease.
	t.Cleanup(func() { require.NoError(t,parent.Close()) })
	require.NoError(t,os.Mkdir("uninitialized",0700))
	child, err := os.OpenRoot("uninitialized")
	require.NoError(t,err)
	// Close the actual fixture child root even after expected admission failure.
	t.Cleanup(func() { require.NoError(t,child.Close()) })
	local, err := parseLocalRepositoryEnvironment([]byte("GIT_DIR\nGIT_INDEX_FILE\n"))
	require.NoError(t,err)
	_, err = captureNativeSubmoduleCaller(parent,child,"uninitialized",local)
	require.Error(t,err)
}
