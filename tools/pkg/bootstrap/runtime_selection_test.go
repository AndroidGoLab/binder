package bootstrap

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSelectedSpellingRetainsSymlinkDotDot verifies real kernel path semantics.
//
// Example: alias/../index resolves after alias traversal, not lexical cleaning.
func TestSelectedSpellingRetainsSymlinkDotDot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real", "deeper"), 0700); err != nil { t.Fatal(err) }
	if err := os.Symlink("real/deeper", filepath.Join(root, "alias")); err != nil { t.Fatal(err) }
	selected := filepath.Join(root, "real", "index")
	context := OriginalGitContext{GitDir: []byte(root), IndexPath: []byte(selected)}
	lease, err := AcquireDiscoveredIndex([]string{"GIT_INDEX_FILE=alias/../index"}, root, context)
	if err != nil { t.Fatal(err) }
	if lease.IndexPath() != selected { t.Fatal("selected index was lexically normalized") }
	if _, err := os.Lstat(filepath.Join(root, "index.lock")); !os.IsNotExist(err) { t.Fatal("locked guessed parent index") }
	if err := lease.Close(); err != nil { t.Fatal(err) }
}
