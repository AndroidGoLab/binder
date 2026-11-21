package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// fixtureFileMode makes test data readable without granting execution.
	//
	// Example: generated Go fixtures use this mode.
	fixtureFileMode = 0o644
	// fixtureExecutableMode gives test scripts and mode fixtures execute bits.
	//
	// Example: a fake make command is executable.
	fixtureExecutableMode = 0o755
)

// TestCompareOwned checks additions, deletions, modifications, and index ownership.
//
// Example: matching generated files are accepted only when tracked.
func TestCompareOwned(t *testing.T) {
	t.Parallel()
	original := t.TempDir()
	generated := t.TempDir()
	// write stores a fixture beneath one comparison root.
	//
	// Example: write a stale output into the original fixture.
	write := func(
		root string,
		path string,
		content string,
	) {
		t.Helper()
		name := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(name), directoryMode))
		require.NoError(t, os.WriteFile(name, []byte(content), fixtureFileMode))
	}
	write(original, "same.go", "same")
	write(generated, "same.go", "same")
	write(original, "changed.go", "old")
	write(generated, "changed.go", "new")
	write(original, "deleted.go", "old")
	write(generated, "added.go", "new")
	write(original, "untracked.go", "same")
	write(generated, "untracked.go", "same")
	write(original, "mode.go", "same")
	write(generated, "mode.go", "same")
	require.NoError(t, os.Chmod(filepath.Join(original, "mode.go"), fixtureExecutableMode))
	write(original, "type.go", "same")
	require.NoError(t, os.Symlink("same.go", filepath.Join(generated, "type.go")))
	owned := map[string]bool{"same.go": true, "changed.go": true, "deleted.go": true, "added.go": true, "untracked.go": true, "mode.go": true, "type.go": true}
	tracked := map[string]bool{"same.go": true, "changed.go": true, "deleted.go": true, "mode.go": true, "type.go": true}
	problems, err := compareOwned(original, generated, owned, tracked)
	require.NoError(t, err)
	joined := strings.Join(problems, "\n")
	for _, path := range []string{"changed.go", "deleted.go", "added.go", "untracked.go", "mode.go", "type.go"} {
		assert.Contains(t, joined, path)
	}
	assert.NotContains(t, joined, "same.go")
}

// TestSnapshotCopiesDirtyInputs excludes Git metadata without excluding AIDL.
//
// Example: ignored AIDL under an AOSP build directory remains an input.
func TestSnapshotCopiesDirtyInputs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for path, content := range map[string]string{
		"tools/pkg/3rdparty/project/build/new.aidl": "dirty AIDL",
		"tools/pkg/3rdparty/project/.git": "gitdir: outside",
		".git/index": "index",
		"specs/pkg/overlay.yaml": "overlay",
	} {
		full := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), directoryMode))
		require.NoError(t, os.WriteFile(full, []byte(content), fixtureFileMode))
	}
	require.NoError(t, os.Symlink("overlay.yaml", filepath.Join(root, "specs/pkg/alias.yaml")))
	dst := filepath.Join(t.TempDir(), "snapshot")
	require.NoError(t, snapshot(root, dst))
	for _, path := range []string{"tools/pkg/3rdparty/project/build/new.aidl", "specs/pkg/overlay.yaml"} {
		_, err := os.Stat(filepath.Join(dst, path))
		assert.NoError(t, err, path)
	}
	dirtyAIDL, err := os.ReadFile(filepath.Join(dst, "tools/pkg/3rdparty/project/build/new.aidl"))
	require.NoError(t, err)
	assert.Equal(t, "dirty AIDL", string(dirtyAIDL))
	_, err = os.Stat(filepath.Join(dst, "tools/pkg/3rdparty/project/.git"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	target, err := os.Readlink(filepath.Join(dst, "specs/pkg/alias.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "overlay.yaml", target)
	_, err = os.Stat(filepath.Join(dst, ".git"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// TestSnapshotRejectsEscapingSymlink protects the original filesystem.
//
// Example: an input link to a parent directory cannot be written through.
func TestSnapshotRejectsEscapingSymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(root, "outside")))
	require.Error(t, snapshot(root, filepath.Join(t.TempDir(), "snapshot")))
}

// TestSnapshotCopiesContainedDanglingSymlinks preserves pinned corpus links.
//
// Example: a missing AOSP header stays missing in the isolated snapshot.
func TestSnapshotCopiesContainedDanglingSymlinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dst := filepath.Join(t.TempDir(), "snapshot")
	links := map[string]string{
		"tools/pkg/3rdparty/frameworks-base/native/android/include/android/multinetwork.h": "../../../../../native/include/android/multinetwork.h",
		"tools/pkg/3rdparty/frameworks-native/include/private/binder":                      "../../libs/binder/include/private/binder",
		"tools/pkg/3rdparty/system-vold/.clang-format":                                     "../../build/soong/scripts/system-clang-format",
	}
	for path, target := range links {
		link := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
		require.NoError(t, os.Symlink(target, link))
	}
	require.NoError(t, snapshot(root, dst))
	for path, target := range links {
		link := filepath.Join(dst, path)
		copied, err := os.Readlink(link)
		require.NoError(t, err)
		assert.Equal(t, target, copied)
		_, err = os.Stat(link)
		assert.ErrorIs(t, err, os.ErrNotExist)
	}
}

// TestSnapshotRejectsUncontainedSymlinks checks the snapshot isolation boundary.
//
// Example: a missing absolute target is rejected rather than copied.
func TestSnapshotRejectsUncontainedSymlinks(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"above-root", "ascent-after-link", "missing-absolute", "existing-outside"} {
		t.Run(name,
			// Exercise each invalid target in an otherwise isolated checkout.
			func(t *testing.T) {
				t.Parallel()
				parent := t.TempDir()
				root := filepath.Join(parent, "checkout")
				dir := filepath.Join(root, "inputs")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				var target string
				switch name {
				case "above-root":
					target = "../../Missing.aidl"
				case "ascent-after-link":
					require.NoError(t, os.Symlink("missing-dir", filepath.Join(dir, "via")))
					target = "via/../Missing.aidl"
				case "missing-absolute":
					target = filepath.Join(parent, "Missing.aidl")
				case "existing-outside":
					require.NoError(t, os.WriteFile(filepath.Join(parent, "External.aidl"), []byte("parcelable External;"), 0o644))
					target = "../../External.aidl"
				}
				require.NoError(t, os.Symlink(target, filepath.Join(dir, "Input.aidl")))
				require.Error(t, snapshot(root, filepath.Join(parent, "snapshot")))
			})
	}
}

// TestCleanOwnedPreservesHandwrittenNeighbors exercises generated-only cleanup.
//
// Example: a generated spec is removed while its overlay remains.
func TestCleanOwnedPreservesHandwrittenNeighbors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for path, content := range map[string]string{
		"pkg/generated.go": "// Code generated by aidlgen. DO NOT EDIT.\npackage pkg\n",
		"pkg/custom.go": "package pkg\n",
		"pkg/fixture_test.go": "package pkg\nvar s = `\n// Code generated by aidlgen. DO NOT EDIT.\n`\n",
		"specs/pkg/spec.yaml": "generated",
		"specs/pkg/overlay.yaml": "custom",
	} {
		full := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), directoryMode))
		require.NoError(t, os.WriteFile(full, []byte(content), fixtureFileMode))
	}
	owned, producers, err := inventory(root, "", nil)
	require.NoError(t, err)
	require.NoError(t, cleanOwned(root, owned, nil, producers))
	for _, path := range []string{"pkg/generated.go", "specs/pkg/spec.yaml"} {
		_, err := os.Stat(filepath.Join(root, path))
		assert.ErrorIs(t, err, os.ErrNotExist, path)
	}
	for _, path := range []string{"pkg/custom.go", "pkg/fixture_test.go", "specs/pkg/overlay.yaml"} {
		_, err := os.Stat(filepath.Join(root, path))
		assert.NoError(t, err, path)
	}
	data, err := os.ReadFile(filepath.Join(root, "pkg", "fixture_test.go"))
	require.NoError(t, err)
	assert.Equal(t, "package pkg\nvar s = `\n// Code generated by aidlgen. DO NOT EDIT.\n`\n", string(data))
}

// TestCleanOwnedRejectsEscapingParent prevents cleanup outside the checkout.
//
// Example: a symlinked output directory cannot delete a caller's file.
func TestCleanOwnedRejectsEscapingParent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	path := filepath.Join(outside, "generated.go")
	require.NoError(t, os.WriteFile(path, []byte("// Code generated by aidlgen. DO NOT EDIT.\n"), fixtureFileMode))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "pkg")))
	require.Error(t, cleanOwned(root, map[string]bool{"pkg/generated.go": true}, nil, nil))
	_, err := os.Stat(path)
	require.NoError(t, err)
}
