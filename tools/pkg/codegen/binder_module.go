package codegen

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// BinderModulePath identifies the Go module that owns Binder's emitted proxies.
//
// Example: the CLI scans only the module whose import path is github.com/AndroidGoLab/binder.
const BinderModulePath = "github.com/AndroidGoLab/binder"

// FindBinderModuleRoot finds the nearest ancestor that declares the Binder module.
// It returns an empty path if no ancestor is the Binder module.
//
// Example: a foreign go.mod nested under Binder does not become a proxy output owner.
func FindBinderModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("locating Binder module from working directory: %w", err)
	}
	for {
		path := filepath.Join(dir, "go.mod")
		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			if declaresBinderModule(data) {
				return dir, nil
			}
		case !errors.Is(err, fs.ErrNotExist):
			return "", fmt.Errorf("reading module declaration %s: %w", path, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// declaresBinderModule recognizes Binder's module directive in a go.mod file.
//
// Example: a bare or quoted Binder import path identifies the same module.
func declaresBinderModule(data []byte) bool {
	for len(data) != 0 {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		fields := bytes.Fields(line)
		if len(fields) >= 2 && bytes.Equal(fields[0], []byte("module")) {
			return bytes.Equal(fields[1], []byte(BinderModulePath)) ||
				bytes.Equal(fields[1], []byte(`"`+BinderModulePath+`"`))
		}
	}
	return false
}
