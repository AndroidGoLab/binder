package versionaware

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/stretchr/testify/require"
)

func TestResolveMethodRetriesIncompleteSources(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "optional.jar")
	require.NoError(t, os.WriteFile(path, []byte("not a JAR"), 0600))
	cachePath := filepath.Join(dir, "codes.gob")
	legacy := VersionTable{"test.Known": {"recorded": 99}}
	require.True(t, saveCachedTable(t.Context(), cachePath, resolvedTableFingerprint(0, ""), legacy, []string{path}))
	tr := &Transport{sourceDirectories: []string{dir}, cachePath: cachePath}
	tr.supplemental = VersionTable{"test.Known": {"recorded": 42}}
	_, err := tr.ResolveMethod(t.Context(), "test.Known", "recorded")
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
	require.Nil(t, metadata.Signature)
	_, err = tr.ResolveMethod(t.Context(), "test.Known", "missing")
	require.ErrorIs(t, err, binder.ErrUnknownMethod)
	_, err = tr.ResolveMethod(t.Context(), "test.Unknown", "missing")
	require.ErrorIs(t, err, binder.ErrUnknownDescriptor)
}
