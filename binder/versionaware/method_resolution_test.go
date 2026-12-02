package versionaware

import (
	"archive/zip"
	"encoding/gob"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unicode"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/stretchr/testify/require"
)

func TestResolveMethodRetriesIncompleteSources(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "optional.jar")
	require.NoError(t, os.WriteFile(path, []byte("not a JAR"), 0600))
	cachePath := filepath.Join(dir, "codes.gob")
	old, err := os.Create(cachePath)
	require.NoError(t, err)
	require.NoError(t, gob.NewEncoder(old).Encode(struct {
		Table       VersionTable
		ScannedJARs []string
	}{
		Table: VersionTable{"test.Known": {"recorded": 99}}, ScannedJARs: []string{path},
	}))
	require.NoError(t, old.Close())
	tr := &Transport{sourceDirectories: []string{dir}, cachePath: cachePath}
	tr.supplemental = VersionTable{"test.Known": {"recorded": 42}}
	_, err = tr.ResolveCode(t.Context(), "test.Known", "recorded")
	require.ErrorAs(t, err, new(binder.MethodResolutionError))
	require.NotErrorIs(t, err, binder.ErrUnknownDescriptor)
	file, err := os.Create(path)
	require.NoError(t, err)
	archive := zip.NewWriter(file)
	_, err = archive.Create("META-INF/MANIFEST.MF")
	require.NoError(t, err)
	require.NoError(t, archive.Close())
	require.NoError(t, file.Close())
	metadata, err := tr.ResolveMethod(t.Context(), "test.Known", "recorded")
	require.NoError(t, err)
	require.Equal(t, binder.TransactionCode(42), metadata.Code)
	code, err := tr.ResolveCode(t.Context(), "test.Known", "recorded")
	require.NoError(t, err)
	require.Equal(t, metadata.Code, code)
	require.Nil(t, metadata.Signature)
	_, err = tr.ResolveMethod(t.Context(), "test.Known", "missing")
	require.ErrorIs(t, err, binder.ErrUnknownMethod)
	_, err = tr.ResolveMethod(t.Context(), "test.Unknown", "missing")
	require.ErrorIs(t, err, binder.ErrUnknownDescriptor)
}

func TestDiscoverMethodDirectoriesSkipsFileMount(t *testing.T) {
	t.Parallel()
	root := methodMountRoot(t)
	fileMount := filepath.Join(root, "inventory.xml")
	require.NoError(t, os.WriteFile(fileMount, nil, 0600))
	javaDir := filepath.Join(root, "com.example.active", "javalib")
	require.NoError(t, os.MkdirAll(javaDir, 0700))
	jar := filepath.Join(javaDir, "service.jar")
	file, err := os.Create(jar)
	require.NoError(t, err)
	archive := zip.NewWriter(file)
	_, err = archive.Create("META-INF/MANIFEST.MF")
	require.NoError(t, err)
	require.NoError(t, archive.Close())
	require.NoError(t, file.Close())
	noJava := filepath.Join(root, "com.example.native")
	require.NoError(t, os.Mkdir(noJava, 0700))

	mounts := writeMethodMounts(t, fileMount, noJava, filepath.Dir(javaDir))
	dirs, err := discoverMethodDirectories(mounts, root+string(os.PathSeparator))
	require.NoError(t, err)
	require.Equal(t, []string{frameworkJARDir, javaDir}, dirs)
	paths, _, err := methodSourceInventory(t.Context(), dirs[1:])
	require.NoError(t, err)
	require.Equal(t, []string{jar}, paths)
}

func TestDiscoverMethodDirectoriesRejectsBrokenJavaDir(t *testing.T) {
	t.Parallel()
	root := methodMountRoot(t)
	mount := filepath.Join(root, "com.example.active")
	require.NoError(t, os.Mkdir(mount, 0700))
	file := filepath.Join(mount, "regular")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	javaDir := filepath.Join(mount, "javalib")
	require.NoError(t, os.Symlink(filepath.Join(file, "subdir"), javaDir))

	dirs, err := discoverMethodDirectories(writeMethodMounts(t, mount), root+string(os.PathSeparator))
	require.ErrorIs(t, err, syscall.ENOTDIR)
	require.ErrorContains(t, err, javaDir)
	require.Nil(t, dirs)
}

func TestDiscoverMethodDirectoriesReportsFailedMountConfirmation(t *testing.T) {
	t.Parallel()
	root := methodMountRoot(t)
	file := filepath.Join(root, "regular")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	mount := filepath.Join(file, "nested")
	javaDir := filepath.Join(mount, "javalib")

	dirs, err := discoverMethodDirectories(writeMethodMounts(t, mount), root+string(os.PathSeparator))
	require.ErrorIs(t, err, syscall.ENOTDIR)
	require.ErrorContains(t, err, javaDir+":")
	require.ErrorContains(t, err, mount+":")
	require.Nil(t, dirs)
}

func methodMountRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if !strings.Contains(root, "@") && strings.IndexFunc(root, unicode.IsSpace) == -1 {
		return root
	}
	// Linux mount rows use whitespace delimiters and @ denotes a versioned APEX.
	root, err := os.MkdirTemp("/tmp", "binder-method-mounts-")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	return root
}

func writeMethodMounts(t *testing.T, targets ...string) string {
	t.Helper()
	var rows strings.Builder
	for _, target := range targets {
		rows.WriteString("/dev/loop0 " + target + " ext4 ro 0 0\n")
	}
	path := filepath.Join(t.TempDir(), "mounts")
	require.NoError(t, os.WriteFile(path, []byte(rows.String()), 0600))
	return path
}
