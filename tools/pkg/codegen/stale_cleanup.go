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
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if err := removeStaleGeneratedFiles(path, expectedFiles, generatedDirs); err != nil {
				return err
			}
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") || expectedFiles[path] {
			continue
		}
		producer, err := ReadGeneratedProducer(path)
		if err != nil {
			return fmt.Errorf("classifying %s: %w", path, err)
		}
		if producer == ProducerAIDL {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	if generatedDirs[dir] {
		return nil
	}
	entries, err = os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// removeSkippedGeneratedFile rejects a handwritten skipped-definition collision.
//
// Example: an old marked output may be removed when its definition is skipped.
func removeSkippedGeneratedFile(path string) error {
	producer, err := ReadGeneratedProducer(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if producer != ProducerAIDL {
		return fmt.Errorf("refusing to remove handwritten file %s", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
