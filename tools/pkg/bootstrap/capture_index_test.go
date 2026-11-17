package bootstrap

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestCaptureUsesSelectedIndex preserves caller selection and private byte custody.
//
// Example: a selected index outside gitDir is not replaced by gitDir/index.
func TestCaptureUsesSelectedIndex(t *testing.T) {
	t.Parallel()
	gitDir := t.TempDir()
	selected := filepath.Join(t.TempDir(), "selected-index")
	original := indexFixture(0, 0x2000)
	if err := os.WriteFile(selected, original, 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(gitDir, "index"), []byte("not selected"), 0600); err != nil { t.Fatal(err) }
	handoff := t.TempDir()
	capture, err := CaptureRawIndex(selected, gitDir, handoff, "sha1")
	if err != nil { t.Fatal(err) }
	if capture.Inode == 0 || len(capture.Files) != 1 || string(capture.Files[0].Path) != "raw-index/index" || capture.Entries[0].ExtendedFlags != 0x2000 { t.Fatalf("wrong selected capture %+v", capture) }
	if err := os.WriteFile(selected, []byte("new generation"), 0600); err != nil { t.Fatal(err) }
	got, err := os.ReadFile(filepath.Join(handoff, "raw-index", "index"))
	if err != nil || !bytes.Equal(got, original) { t.Fatal("captured bytes followed original mutation") }
	if _, err := CaptureRawIndex(selected, gitDir, handoff, "sha1"); err == nil { t.Fatal("overwrote existing handoff") }
}
