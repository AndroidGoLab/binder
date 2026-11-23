package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestProxyDiscoveryRejectsIncompleteInput preserves the CLI tree when an eligible source cannot be read.
//
// Example: a missing emitted proxy cannot silently remove its command from the next publication.
func TestProxyDiscoveryRejectsIncompleteInput(t *testing.T) {
	// The generator owns package-level inventory and discovers its module from cwd.
	root := t.TempDir()
	t.Chdir(root)
	require.NoError(t, os.WriteFile("go.mod", []byte("module "+modulePath+"\n"), cliFixtureFileMode))
	pkg := filepath.Join(root, "example")
	require.NoError(t, os.Mkdir(pkg, cliFixtureDirMode))
	proxy := `package example

import "context"

type ExampleProxy struct{}

func NewExampleProxy() *ExampleProxy { return &ExampleProxy{} }

func (p *ExampleProxy) Present(
	ctx context.Context,
) error {
	return ctx.Err()
}
`
	require.NoError(t, os.WriteFile(filepath.Join(pkg, "visible.go"), []byte(proxy), cliFixtureFileMode))
	missing := filepath.Join(pkg, "unreadable.go")
	second := `package example

import "context"

func (p *ExampleProxy) Missing(
	ctx context.Context,
) error {
	return ctx.Err()
}
`
	require.NoError(t, os.WriteFile(missing, []byte(second), cliFixtureFileMode))
	for _, excludedDir := range []string{".git", "vendor", "tools", "cmd", "specs"} {
		require.NoError(t, os.Mkdir(excludedDir, cliFixtureDirMode))
		require.NoError(t, os.Symlink("absent", filepath.Join(excludedDir, "ignored.go")))
	}
	require.NoError(t, os.Symlink("absent", filepath.Join(pkg, "ignored_test.go")))

	require.NoError(t, scanGoProxyMethods(root))
	key := modulePath + "/example:Present"
	require.Contains(t, knownGoProxyMethods, key)
	require.Contains(t, knownGoProxyMethods, modulePath+"/example:Missing")
	require.True(t, knownGoProxyConstructors[modulePath+"/example:NewExampleProxy"])

	// A dangling link produces a deterministic ReadFile error even when tests run as root.
	require.NoError(t, os.Remove(missing))
	require.NoError(t, os.Symlink("absent", missing))
	output := filepath.Join(root, "cli-output")
	err := run(filepath.Join(root, "specs"), output, "")
	require.ErrorIs(t, err, os.ErrNotExist)
	var pathErr *os.PathError
	require.ErrorAs(t, err, &pathErr)
	require.Equal(t, missing, pathErr.Path)
	_, err = os.Stat(output)
	require.ErrorIs(t, err, os.ErrNotExist, "incomplete discovery must not publish a partial CLI tree")
}
