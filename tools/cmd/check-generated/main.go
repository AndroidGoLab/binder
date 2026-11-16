// Command check-generated verifies generated files in an isolated snapshot.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/codegen"
)

// main reports verification failures to the caller.
//
// Example: make check-generated invokes this command from the repository root.
func main() {
	clean := flag.Bool("clean", false, "remove generated outputs without regenerating")
	flag.Parse()
	run := verify
	if *clean { run = cleanCurrent }
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// cleanCurrent removes only generator-owned outputs from the current checkout.
//
// Example: make clean retains overlays and handwritten Go files.
func cleanCurrent() error {
	root, err := os.Getwd()
	if err != nil { return err }
	index, err := indexFiles()
	if err != nil { return err }
	owned, err := inventory(root, index)
	if err != nil { return err }
	return cleanOwned(root, owned, index)
}

// cleanOwned removes known outputs without following a path outside root.
//
// Example: a marked generated file is removed but a handwritten collision fails.
func cleanOwned(root string, owned, index map[string]bool) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil { return err }
	for path := range owned {
		if path == "README.md" { continue }
		full := filepath.Join(root, path)
		parent, err := filepath.EvalSymlinks(filepath.Dir(full))
		if errors.Is(err, fs.ErrNotExist) { continue }
		if err != nil { return fmt.Errorf("resolving output %s: %w", path, err) }
		rel, err := filepath.Rel(realRoot, parent)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) { return fmt.Errorf("output %s escapes checkout", path) }
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) { continue }
		if err != nil { return fmt.Errorf("reading output %s: %w", path, err) }
		if !info.Mode().IsRegular() { return fmt.Errorf("refusing to remove non-regular output %s", path) }
		isSpec := strings.HasPrefix(path, "specs"+string(filepath.Separator)) && filepath.Base(path) == "spec.yaml"
		nativePath := filepath.Join("native_impls", path)
		_, nativeErr := os.Lstat(filepath.Join(root, nativePath))
		if nativeErr != nil && !errors.Is(nativeErr, fs.ErrNotExist) { return nativeErr }
		isNative := nativeErr == nil || index[nativePath]
		if !isSpec && !isNative {
			marked := false
			for _, producer := range codegen.GeneratedProducers {
				generated, err := codegen.ReadGeneratedBy(full, producer)
				if err != nil { return fmt.Errorf("reading output %s: %w", path, err) }
				if generated { marked = true; break }
			}
			if !marked { return fmt.Errorf("refusing to remove handwritten file %s", path) }
		}
		if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) { return fmt.Errorf("removing output %s: %w", path, err) }
	}
	return nil
}

// commandOutput runs a read-only command in the original checkout.
//
// Example: commandOutput("git", "ls-files", "-z") returns index paths.
func commandOutput(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil { return nil, fmt.Errorf("%s: %w: %s", name, err, stderr.String()) }
	return out, nil
}

// verify snapshots the working tree, regenerates it, and compares owned paths.
//
// Example: staged additions are accepted while untracked generated files fail.
func verify() (result error) {
	root, err := os.Getwd()
	if err != nil { return err }
	workspace, err := commandOutput("go", "env", "GOWORK")
	if err != nil { return err }
	if value := strings.TrimSpace(string(workspace)); value != "" && value != "off" { return fmt.Errorf("active Go workspace %s cannot be isolated; run with GOWORK=off", value) }
	if err := validateSubmodules(root); err != nil { return err }
	index, err := indexFiles()
	if err != nil { return err }
	owned, err := inventory(root, index)
	if err != nil { return err }
	tempBase, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil { return err }
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil { return err }
	relTmp, err := filepath.Rel(realRoot, tempBase)
	if err != nil { return err }
	if relTmp != ".." && !strings.HasPrefix(relTmp, ".."+string(filepath.Separator)) { return fmt.Errorf("temporary directory must be outside the checkout: %s", tempBase) }
	tmp, err := os.MkdirTemp(tempBase, "binder-check-generated-")
	if err != nil { return err }
	defer func() { result = errors.Join(result, os.RemoveAll(tmp)) }()
	copyRoot := filepath.Join(tmp, "checkout")
	if err := snapshot(root, copyRoot); err != nil { return err }
	snapshotOwned, err := inventory(copyRoot, nil)
	if err != nil { return err }
	for path := range snapshotOwned { owned[path] = true }
	baseline := filepath.Join(tmp, "baseline")
	if err := captureBaseline(copyRoot, baseline); err != nil { return err }
	if err := cleanOwned(copyRoot, owned, index); err != nil { return err }
	cmd := exec.Command("make", "-j1", "generate", "cli", "readme")
	cmd.Dir = copyRoot
	cmd.Env = append(os.Environ(), "GOWORK=off")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil { return fmt.Errorf("regenerating: %w", err) }
	regenerated, err := inventory(copyRoot, nil)
	if err != nil { return err }
	for path := range regenerated { owned[path] = true }
	problems, err := compareOwned(baseline, copyRoot, owned, index)
	if err != nil { return err }
	if len(problems) != 0 { return fmt.Errorf("generated files differ or are untracked:\n%s", strings.Join(problems, "\n")) }
	return nil
}

// indexFiles reads the tracked set and generated markers from the current index.
//
// Example: a staged new generated file is considered tracked.
func indexFiles() (map[string]bool, error) {
	out, err := commandOutput("git", "ls-files", "-z", "--cached")
	if err != nil { return nil, err }
	files := make(map[string]bool)
	for _, path := range strings.Split(string(out), "\x00") { if path != "" { files[filepath.FromSlash(path)] = true } }
	return files, nil
}

// validateSubmodules rejects missing initialized sources without fetching them.
//
// Example: an empty submodule directory fails instead of producing fewer specs.
func validateSubmodules(root string) error {
	out, err := commandOutput("git", "config", "--file", ".gitmodules", "--get-regexp", "^submodule\\..*\\.path$")
	if err != nil { return err }
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 { return fmt.Errorf("invalid submodule path entry %q", line) }
		dir := filepath.Join(root, fields[1])
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil { return fmt.Errorf("submodule %s is not initialized: %w", fields[1], err) }
		entries, err := os.ReadDir(dir)
		if err != nil { return fmt.Errorf("reading submodule %s: %w", fields[1], err) }
		if len(entries) <= 1 { return fmt.Errorf("submodule %s has no worktree contents", fields[1]) }
	}
	return nil
}

// snapshot copies filesystem inputs without copying Git metadata or scratch caches.
//
// Example: dirty and ignored AIDL sources are copied alongside tracked files.
func snapshot(root, dst string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil { return walkErr }
		rel, err := filepath.Rel(root, path)
		if err != nil { return err }
		if rel == ".git" || entry.Name() == ".git" || rel == ".worktrees" || rel == "build" || rel == filepath.Join("proofs", ".lake") {
			if entry.IsDir() { return filepath.SkipDir }; return nil
		}
		target := filepath.Join(dst, rel)
		info, err := entry.Info()
		if err != nil { return err }
		if entry.IsDir() { return os.MkdirAll(target, info.Mode().Perm()) }
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil { return fmt.Errorf("resolving %s: %w", rel, err) }
			inside, err := filepath.Rel(root, resolved)
			if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) { return fmt.Errorf("symlink %s escapes checkout", rel) }
			link, err := os.Readlink(path)
			if err != nil { return err }
			if filepath.IsAbs(link) { return fmt.Errorf("absolute symlink %s cannot be isolated", rel) }
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() { return fmt.Errorf("unsupported input %s (%s)", rel, info.Mode()) }
		// Root executable binaries are build artifacts, not source inputs.
		if filepath.Dir(rel) == "." && info.Mode()&0o111 != 0 {
			f, err := os.Open(path); if err != nil { return err }
			var magic [4]byte; n, readErr := f.Read(magic[:]); closeErr := f.Close()
			if readErr != nil && !errors.Is(readErr, io.EOF) { return readErr }; if closeErr != nil { return closeErr }
			if n == 4 && string(magic[:]) == "\x7fELF" { return nil }
		}
		return copyFile(path, target, info.Mode().Perm())
	})
}

// copyFile copies a regular file and propagates read, write, and close errors.
//
// Example: copyFile preserves a source file's executable permission.
func copyFile(src, dst string, mode fs.FileMode) (result error) {
	in, err := os.Open(src); if err != nil { return err }
	defer func() { result = errors.Join(result, in.Close()) }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode); if err != nil { return err }
	defer func() { result = errors.Join(result, out.Close()) }()
	if err := out.Chmod(mode); err != nil { return err }
	_, err = io.Copy(out, in)
	return err
}

// captureBaseline retains possible generated paths from the isolated snapshot.
//
// Example: a handwritten file at a newly generated path can be compared later.
func captureBaseline(root, dst string) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil { return walkErr }
		rel, err := filepath.Rel(root, path)
		if err != nil { return err }
		if entry.IsDir() {
			if rel == filepath.Join("tools", "pkg", "3rdparty") || rel == filepath.Join("tools", "pkg", "3rdparty-api35") { return filepath.SkipDir }
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if filepath.Ext(rel) != ".go" && !(strings.HasPrefix(rel, "specs"+string(filepath.Separator)) && entry.Name() == "spec.yaml") && rel != "README.md" { return nil }
		info, err := entry.Info()
		if err != nil { return err }
		target := filepath.Join(dst, rel)
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil { return err }
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() { return fmt.Errorf("unsupported baseline file %s", rel) }
		return copyFile(path, target, info.Mode().Perm())
	})
}

// inventory finds generator-owned paths using generator markers and producers.
//
// Example: generated specs and copied native Go files are owned outputs.
func inventory(root string, index map[string]bool) (map[string]bool, error) {
	owned := map[string]bool{"README.md": true}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil { return walkErr }
		rel, err := filepath.Rel(root, path); if err != nil { return err }
		if entry.IsDir() {
			if entry.Name() == ".git" || rel == "build" || rel == ".worktrees" || rel == filepath.Join("tools", "pkg", "3rdparty") || rel == filepath.Join("tools", "pkg", "3rdparty-api35") || rel == filepath.Join("proofs", ".lake") { return filepath.SkipDir }
			return nil
		}
		if strings.HasPrefix(rel, "native_impls"+string(filepath.Separator)) && filepath.Ext(rel) == ".go" { owned[strings.TrimPrefix(rel, "native_impls"+string(filepath.Separator))] = true; return nil }
		if strings.HasPrefix(rel, "specs"+string(filepath.Separator)) && entry.Name() == "spec.yaml" { owned[rel] = true; return nil }
		if filepath.Ext(rel) != ".go" { return nil }
		data, err := os.ReadFile(path); if err != nil { return err }
		for _, producer := range codegen.GeneratedProducers {
			if codegen.GeneratedBy(data, producer) { owned[rel] = true; break }
		}
		return nil
	})
	if err != nil { return nil, err }
	if index == nil { return owned, nil }
	// The index retains paths and markers for packages deleted from the worktree.
	args := []string{"grep", "--cached", "-l", "-z"}
	for _, producer := range codegen.GeneratedProducers { args = append(args, "-e", "^// Code generated by "+producer+"\\.") }
	args = append(args, "--", "*.go")
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil { var exit *exec.ExitError; if !errors.As(err, &exit) || exit.ExitCode() != 1 { return nil, fmt.Errorf("reading indexed generated files: %w", err) } }
	for _, path := range strings.Split(string(out), "\x00") { if path != "" { owned[filepath.FromSlash(path)] = true } }
	for path := range index {
		if strings.HasPrefix(path, "specs"+string(filepath.Separator)) && filepath.Base(path) == "spec.yaml" { owned[path] = true }
		if strings.HasPrefix(path, "native_impls"+string(filepath.Separator)) && filepath.Ext(path) == ".go" { owned[strings.TrimPrefix(path, "native_impls"+string(filepath.Separator))] = true }
	}
	return owned, nil
}

// compareOwned compares the union of owned paths and reports untracked output.
//
// Example: a matching but untracked generated file is still reported.
func compareOwned(original, generated string, owned, tracked map[string]bool) ([]string, error) {
	var problems []string
	for path := range owned {
		a, aErr := os.Lstat(filepath.Join(original, path))
		b, bErr := os.Lstat(filepath.Join(generated, path))
		if aErr != nil && !errors.Is(aErr, fs.ErrNotExist) { return nil, aErr }
		if bErr != nil && !errors.Is(bErr, fs.ErrNotExist) { return nil, bErr }
		if aErr != nil && bErr != nil { continue }
		if !tracked[path] { problems = append(problems, path+": not tracked") }
		if aErr != nil || bErr != nil { problems = append(problems, path+": added or deleted"); continue }
		if a.Mode().Type() != b.Mode().Type() { problems = append(problems, path+": type changed"); continue }
		if a.Mode().IsRegular() && (a.Mode()&0o111 != 0) != (b.Mode()&0o111 != 0) { problems = append(problems, path+": executable mode changed") }
		var left, right []byte
		var err error
		if a.Mode()&os.ModeSymlink != 0 {
			var x, y string
			x, err = os.Readlink(filepath.Join(original, path)); if err != nil { return nil, err }
			y, err = os.Readlink(filepath.Join(generated, path)); if err != nil { return nil, err }
			left, right = []byte(x), []byte(y)
		} else if a.Mode().IsRegular() {
			left, err = os.ReadFile(filepath.Join(original, path)); if err != nil { return nil, err }
			right, err = os.ReadFile(filepath.Join(generated, path)); if err != nil { return nil, err }
		} else { return nil, fmt.Errorf("unsupported generated file type: %s", path) }
		if !bytes.Equal(left, right) { problems = append(problems, path+": content changed") }
	}
	sort.Strings(problems)
	return problems, nil
}
