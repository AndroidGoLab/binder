package bootstrap

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSelectedIndexLeaseUsesGitLockPath checks real mutual exclusion and rollback.
//
// Example: an index symlink and its target cannot acquire different leases.
func TestSelectedIndexLeaseUsesGitLockPath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	index := filepath.Join(root, "index")
	alias := filepath.Join(root, "alias")
	if err := os.WriteFile(index, []byte("original index"), 0600); err != nil { t.Fatal(err) }
	if err := os.Symlink("index", alias); err != nil { t.Fatal(err) }
	lease, err := AcquireSelectedIndex(alias)
	if err != nil { t.Fatal(err) }
	if _, err := AcquireSelectedIndex(index); err == nil { t.Fatal("two selected writers acquired same index") }
	if err := lease.Close(); err != nil { t.Fatal(err) }
	if _, err := os.Lstat(index+".lock"); !os.IsNotExist(err) { t.Fatalf("owned lock retained unexpectedly: %v", err) }
	if got, err := os.ReadFile(index); err != nil || string(got) != "original index" { t.Fatal("index bytes changed") }
}

// TestLeaseRollbackPreservesForeignReplacement checks atomic escrow validation.
//
// Example: cleanup never unlinks a foreign lock swapped into the public name.
func TestLeaseRollbackPreservesForeignReplacement(t *testing.T) {
	t.Parallel()
	index := filepath.Join(t.TempDir(), "index")
	lease, err := AcquireSelectedIndex(index)
	if err != nil { t.Fatal(err) }
	if err := os.Remove(index+".lock"); err != nil { t.Fatal(err) }
	if err := os.WriteFile(index+".lock", []byte("foreign lock"), 0600); err != nil { t.Fatal(err) }
	if err := lease.Close(); err == nil { t.Fatal("foreign lock replacement accepted as owned") }
	if got, err := os.ReadFile(index+".lock"); err != nil || string(got) != "foreign lock" { t.Fatal("foreign lock lost") }
}
