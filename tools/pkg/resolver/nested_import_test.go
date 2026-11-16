package resolver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestResolveNestedImport finds an outer AIDL file for a nested import.
//
// Example: a.Outer.Inner is declared in a/Outer.aidl.
func TestResolveNestedImport(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "a"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "a", "Outer.aidl"), []byte("package a; parcelable Outer { parcelable Inner { int value; } }"), 0o644))
	client := filepath.Join(root, "Client.aidl")
	require.NoError(t, os.WriteFile(client, []byte("package client; import a.Outer.Inner; interface Client { void send(in Inner value); }"), 0o644))

	r := New([]string{root})
	require.NoError(t, r.ResolveFile(client))
	_, found := r.Registry.Lookup("a.Outer.Inner")
	require.True(t, found)
	_, wrong := r.Registry.Lookup("a.Inner")
	require.False(t, wrong)

	require.NoError(t, os.WriteFile(client, []byte("package client; import a.Outer.Missing; interface Client { void send(in Missing value); }"), 0o644))
	strict := New([]string{root})
	require.Error(t, strict.ResolveFile(client))
	permissive := New([]string{root})
	permissive.SetSkipUnresolved(true)
	require.NoError(t, permissive.ResolveFile(client))
	_, found = permissive.Registry.Lookup("a.Outer.Missing")
	require.False(t, found)
}
