package codegen

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/mod/modfile"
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
			binder, err := declaresBinderModule(data)
			if err != nil {
				return "", fmt.Errorf("parsing module declaration %s: %w", path, err)
			}
			if binder {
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

// declaresBinderModule recognizes Binder's module directive in a go.mod file,
// using the Go toolchain's own go.mod grammar (quoted paths, comments, blocks).
// A go.mod that does not parse is an error, not a foreign module.
//
// Example: a bare or quoted Binder import path identifies the same module.
func declaresBinderModule(data []byte) (bool, error) {
	f, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return false, err
	}
	return f.Module != nil && f.Module.Mod.Path == BinderModulePath, nil
}
