package codegen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// removeStaleGeneratedFiles removes obsolete marked files in generated packages.
//
// Example: handwritten neighbors remain when a generated package disappears.
func removeStaleGeneratedFiles(
	dir string,
	expectedFiles map[string]bool,
	generatedDirs map[string]bool,
) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) { return nil }
	if err != nil { return err }
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if !generatedDirs[path] {
				if err := removeStaleGeneratedDir(path); err != nil { return err }
			}
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") || expectedFiles[path] { continue }
		generated, err := ReadGeneratedBy(path, "aidlgen")
		if err != nil { return err }
		if generated {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) { return err }
		}
	}
	return nil
}

// removeStaleGeneratedDir removes marked files and prunes only empty directories.
//
// Example: a custom file prevents its parent directory from being removed.
func removeStaleGeneratedDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) { return nil }
	if err != nil { return err }
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if err := removeStaleGeneratedDir(path); err != nil { return err }
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") { continue }
		generated, err := ReadGeneratedBy(path, "aidlgen")
		if err != nil { return err }
		if generated {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) { return err }
		}
	}
	entries, err = os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) { return nil }
	if err != nil { return err }
	if len(entries) != 0 { return nil }
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) { return err }
	return nil
}

// removeSkippedGeneratedFile rejects a handwritten skipped-definition collision.
//
// Example: an old marked output may be removed when its definition is skipped.
func removeSkippedGeneratedFile(path string) error {
	generated, err := ReadGeneratedBy(path, "aidlgen")
	if errors.Is(err, os.ErrNotExist) { return nil }
	if err != nil { return err }
	if !generated { return fmt.Errorf("refusing to remove handwritten file %s", path) }
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) { return err }
	return nil
}
