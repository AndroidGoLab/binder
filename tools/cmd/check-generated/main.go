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

const (
	// directoryMode permits traversal of baseline directories.
	//
	// Example: baseline copies use this mode for newly created directories.
	directoryMode = 0o755
	// executableBits are the Git-relevant executable permission bits.
	//
	// Example: any executable bit makes a regular file executable in Git.
	executableBits = 0o111
	// elfMagic is the executable and shared-object file signature.
	//
	// Example: root ELF build artifacts begin with these bytes.
	elfMagic = "\x7fELF"
)

// main reports verification failures to the caller.
//
// Example: make check-generated invokes this command from the repository root.
func main() {
	clean := flag.Bool("clean", false, "remove generated outputs without regenerating")
	selectOwnersMode := flag.Bool("internal-select-owners", false, "print the Go owner domain of -handoff's owner-candidates.json")
	handoff := flag.String("handoff", "", "owner handoff directory for -internal-select-owners")
	flag.Parse()
	var err error
	switch {
	case *selectOwnersMode && *clean:
		err = fmt.Errorf("-internal-select-owners and -clean are mutually exclusive")
	case *selectOwnersMode && *handoff == "":
		err = fmt.Errorf("-internal-select-owners requires -handoff")
	case *selectOwnersMode:
		err = selectOwners(*handoff, os.Stdout)
	case *handoff != "":
		err = fmt.Errorf("-handoff requires -internal-select-owners")
	case *clean:
		err = cleanCurrent()
	default:
		err = verify()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// cleanCurrent removes only generator-owned outputs from the current checkout.
//
// Example: make clean retains overlays and handwritten Go files.
func cleanCurrent() error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	index, err := indexFiles()
	if err != nil {
		return err
	}
	owned, producers, err := inventory(root, root, index)
	if err != nil {
		return err
	}
	return cleanOwned(root, owned, index, producers)
}

// cleanOwned removes known outputs without following a path outside root.
//
// Example: a marked generated file is removed but a handwritten collision fails.
func cleanOwned(
	root string,
	owned map[string]bool,
	index map[string]bool,
	producers map[string]codegen.GeneratedProducer,
) error {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	cleaner := outputCleaner{root: root, realRoot: realRoot, index: index, producers: producers}
	for path := range owned {
		if err := cleaner.remove(path); err != nil {
			return err
		}
	}
	return nil
}

// outputCleaner removes inventoried outputs using their captured ownership.
//
// Example: a Go output without an ownership declaration is preserved.
type outputCleaner struct {
	root      string
	realRoot  string
	index     map[string]bool
	producers map[string]codegen.GeneratedProducer
}

// remove deletes one inventoried output without crossing the checkout boundary.
//
// Example: an escaping parent symlink causes an error before any removal.
func (c *outputCleaner) remove(path string) error {
	if path == "README.md" {
		return nil
	}
	full := filepath.Join(c.root, path)
	parent, err := filepath.EvalSymlinks(filepath.Dir(full))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolving output %s: %w", path, err)
	}
	rel, err := filepath.Rel(c.realRoot, parent)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("output %s escapes checkout", path)
	}
	info, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading output %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to remove non-regular output %s", path)
	}
	isSpec := strings.HasPrefix(path, "specs"+string(filepath.Separator)) && filepath.Base(path) == "spec.yaml"
	nativePath := filepath.Join("native_impls", path)
	_, nativeErr := os.Lstat(filepath.Join(c.root, nativePath))
	if nativeErr != nil && !errors.Is(nativeErr, fs.ErrNotExist) {
		return nativeErr
	}
	if !isSpec && nativeErr != nil && !c.index[nativePath] {
		producer, known := c.producers[path]
		if !known || producer == codegen.ProducerNone {
			return fmt.Errorf("refusing to remove unowned file %s", path)
		}
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing output %s: %w", path, err)
	}
	return nil
}

// commandOutput runs a read-only command in the original checkout.
//
// Example: commandOutput("git", "ls-files", "-z") returns index paths.
func commandOutput(
	name string,
	args ...string,
) ([]byte, error) {
	cmd := exec.Command(name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", name, err, stderr.String())
	}
	return out, nil
}

// verify snapshots the working tree, regenerates it, and compares owned paths.
//
// Example: staged additions are accepted while untracked generated files fail.
func verify() (result error) {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	workspace, err := commandOutput("go", "env", "GOWORK")
	if err != nil {
		return err
	}
	if value := strings.TrimSpace(string(workspace)); value != "" && value != "off" {
		return fmt.Errorf("active Go workspace %s cannot be isolated; run with GOWORK=off", value)
	}
	if err := validateSubmodules(root); err != nil {
		return err
	}
	index, err := indexFiles()
	if err != nil {
		return err
	}
	tempBase, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	relTmp, err := filepath.Rel(realRoot, tempBase)
	if err != nil {
		return err
	}
	if relTmp != ".." && !strings.HasPrefix(relTmp, ".."+string(filepath.Separator)) {
		return fmt.Errorf("temporary directory must be outside the checkout: %s", tempBase)
	}
	tmp, err := os.MkdirTemp(tempBase, "binder-check-generated-")
	if err != nil {
		return err
	}
	// Remove scratch even when regeneration or comparison fails.
	//
	// Example: a generator failure still removes the temporary checkout.
	defer func() { result = errors.Join(result, os.RemoveAll(tmp)) }()
	copyRoot := filepath.Join(tmp, "checkout")
	if err := snapshot(root, copyRoot); err != nil {
		return err
	}
	owned, producers, err := inventory(copyRoot, root, index)
	if err != nil {
		return err
	}
	baseline := filepath.Join(tmp, "baseline")
	if err := captureBaseline(copyRoot, baseline); err != nil {
		return err
	}
	if err := cleanOwned(copyRoot, owned, index, producers); err != nil {
		return err
	}
	cmd := exec.Command("make", "-j1", "generate", "cli", "readme")
	cmd.Dir = copyRoot
	cmd.Env = append(os.Environ(), "GOWORK=off")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("regenerating: %w", err)
	}
	regenerated, _, err := inventory(copyRoot, "", nil)
	if err != nil {
		return err
	}
	for path := range regenerated {
		owned[path] = true
	}
	problems, err := compareOwned(baseline, copyRoot, owned, index)
	if err != nil {
		return err
	}
	if len(problems) != 0 {
		return fmt.Errorf("generated files differ or are untracked:\n%s", strings.Join(problems, "\n"))
	}
	return nil
}

// indexFiles reads the tracked set from the current index.
//
// Example: a staged new generated file is considered tracked.
func indexFiles() (map[string]bool, error) {
	out, err := commandOutput("git", "ls-files", "-z", "--cached")
	if err != nil {
		return nil, err
	}
	files := make(map[string]bool)
	for _, path := range strings.Split(string(out), "\x00") {
		if path != "" {
			files[filepath.FromSlash(path)] = true
		}
	}
	return files, nil
}

// validateSubmodules rejects missing initialized sources without fetching them.
//
// Example: an empty submodule directory fails instead of producing fewer specs.
func validateSubmodules(root string) error {
	out, err := commandOutput("git", "config", "--file", ".gitmodules", "--get-regexp", "^submodule\\..*\\.path$")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return fmt.Errorf("invalid submodule path entry %q", line)
		}
		dir := filepath.Join(root, fields[1])
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			return fmt.Errorf("submodule %s is not initialized: %w", fields[1], err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("reading submodule %s: %w", fields[1], err)
		}
		if len(entries) <= 1 {
			return fmt.Errorf("submodule %s has no worktree contents", fields[1])
		}
	}
	return nil
}

// snapshotWalker copies one checkout without following symlinks.
//
// Example: dirty AIDL files are copied into an isolated checkout.
type snapshotWalker struct {
	root string
	dst string
}

// snapshot copies filesystem inputs without copying Git metadata or scratch caches.
//
// Example: dirty and ignored AIDL sources are copied alongside tracked files.
func snapshot(
	root string,
	dst string,
) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("resolving snapshot root: %w", err)
	}

	walker := snapshotWalker{root: root, dst: dst}
	return filepath.WalkDir(root, walker.visit)
}

// visit copies one filesystem entry into the isolated snapshot.
//
// Example: an escaping symlink is rejected before generation can follow it.
func (w *snapshotWalker) visit(
	path string,
	entry fs.DirEntry,
	walkErr error,
) error {
	if walkErr != nil {
		return walkErr
	}
	rel, err := filepath.Rel(w.root, path)
	if err != nil {
		return err
	}
	if rel == ".git" || entry.Name() == ".git" || rel == ".worktrees" || rel == "build" || rel == filepath.Join("proofs", ".lake") {
		if entry.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	target := filepath.Join(w.dst, rel)
	info, err := entry.Info()
	if err != nil {
		return err
	}
	if entry.IsDir() {
		return os.MkdirAll(target, info.Mode().Perm())
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return w.copySymlink(path, rel, target)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported input %s (%s)", rel, info.Mode())
	}
	if filepath.Dir(rel) == "." && info.Mode()&executableBits != 0 {
		binary, err := isELF(path)
		if err != nil {
			return err
		}
		if binary {
			return nil
		}
	}
	return copyFile(path, target, info.Mode().Perm())
}

// copySymlink preserves relative links that cannot leave the checkout.
//
// Example: an upstream symlink to a missing in-tree header stays dangling.
func (w *snapshotWalker) copySymlink(
	path string,
	rel string,
	target string,
) error {
	link, err := os.Readlink(path)
	if err != nil {
		return err
	}
	if filepath.IsAbs(link) {
		return fmt.Errorf("absolute symlink %s cannot be isolated", rel)
	}
	resolved, err := filepath.EvalSymlinks(path)
	switch {
	case err == nil:
		inside, relErr := filepath.Rel(w.root, resolved)
		if relErr != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			return fmt.Errorf("symlink %s escapes checkout", rel)
		}
	case errors.Is(err, fs.ErrNotExist) && danglingTargetContained(rel, link):
		// Preserve absence rather than silently omitting a possible input.
	default:
		return fmt.Errorf("resolving %s: %w", rel, err)
	}
	return os.Symlink(link, target)
}

// danglingTargetContained checks a relative link without cleaning its components.
//
// Example: "../missing/header.h" can be contained, but "via/../header.h"
// cannot be proven contained because "via" could itself be a link.
func danglingTargetContained(
	rel string,
	link string,
) bool {
	depth := strings.Count(rel, string(filepath.Separator))
	descending := false
	for part := range strings.SplitSeq(link, string(filepath.Separator)) {
		switch part {
		case "", ".":
		case "..":
			if descending || depth == 0 {
				return false
			}
			depth--
		default:
			descending = true
		}
	}
	return true
}

// isELF identifies root build artifacts without excluding source files.
//
// Example: an executable ELF binary is omitted from the snapshot.
func isELF(path string) (result bool, resultErr error) {
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	// Close the inspected file and retain any close error.
	//
	// Example: failed close is returned with an ELF read failure.
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	var magic [len(elfMagic)]byte
	n, err := file.Read(magic[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return n == len(magic) && string(magic[:]) == elfMagic, nil
}

// copyFile copies a regular file and propagates read, write, and close errors.
//
// Example: copyFile preserves a source file's executable permission.
func copyFile(
	src string,
	dst string,
	mode fs.FileMode,
) (result error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	// Close the source and retain any read-close error.
	//
	// Example: source close errors are joined with copy errors.
	defer func() { result = errors.Join(result, in.Close()) }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	// Close the destination and retain any write-close error.
	//
	// Example: destination close errors are joined with write errors.
	defer func() { result = errors.Join(result, out.Close()) }()
	if err := out.Chmod(mode); err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return err
}

// baselineWalker captures possible outputs before isolated regeneration.
//
// Example: a handwritten Go file can later be compared with a new output.
type baselineWalker struct {
	root string
	dst string
}

// captureBaseline retains possible generated paths from the isolated snapshot.
//
// Example: a handwritten file at a newly generated path can be compared later.
func captureBaseline(
	root string,
	dst string,
) error {
	walker := baselineWalker{root: root, dst: dst}
	return filepath.WalkDir(root, walker.visit)
}

// visit copies a possible generated output into the comparison baseline.
//
// Example: a spec and README are retained without copying AOSP inputs again.
func (w *baselineWalker) visit(
	path string,
	entry fs.DirEntry,
	walkErr error,
) error {
	if walkErr != nil {
		return walkErr
	}
	rel, err := filepath.Rel(w.root, path)
	if err != nil {
		return err
	}
	if entry.IsDir() {
		if rel == filepath.Join("tools", "pkg", "3rdparty") || rel == filepath.Join("tools", "pkg", "3rdparty-api35") {
			return filepath.SkipDir
		}
		return os.MkdirAll(filepath.Join(w.dst, rel), directoryMode)
	}
	if filepath.Ext(rel) != ".go" &&
		(!strings.HasPrefix(rel, "specs"+string(filepath.Separator)) || entry.Name() != "spec.yaml") &&
		rel != "README.md" {
		return nil
	}
	info, err := entry.Info()
	if err != nil {
		return err
	}
	target := filepath.Join(w.dst, rel)
	if info.Mode()&os.ModeSymlink != 0 {
		link, err := os.Readlink(path)
		if err != nil {
			return err
		}
		return os.Symlink(link, target)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported baseline file %s", rel)
	}
	return copyFile(path, target, info.Mode().Perm())
}

// inventoryWalker collects owned paths and their current producer declarations.
//
// Example: copied native implementations are mapped to their output paths.
type inventoryWalker struct {
	root      string
	owned     map[string]bool
	producers map[string]codegen.GeneratedProducer
}

// visit classifies one filesystem entry without traversing scratch or AOSP inputs.
//
// Example: a marked Go file is added to the output inventory.
func (w *inventoryWalker) visit(
	path string,
	entry fs.DirEntry,
	walkErr error,
) error {
	if walkErr != nil {
		return walkErr
	}
	rel, err := filepath.Rel(w.root, path)
	if err != nil {
		return err
	}
	if entry.IsDir() {
		if entry.Name() == ".git" || rel == "build" || rel == ".worktrees" || rel == filepath.Join("tools", "pkg", "3rdparty") || rel == filepath.Join("tools", "pkg", "3rdparty-api35") || rel == filepath.Join("proofs", ".lake") {
			return filepath.SkipDir
		}
		return nil
	}
	if strings.HasPrefix(rel, "native_impls"+string(filepath.Separator)) && filepath.Ext(rel) == ".go" {
		w.owned[strings.TrimPrefix(rel, "native_impls"+string(filepath.Separator))] = true
		return nil
	}
	if strings.HasPrefix(rel, "specs"+string(filepath.Separator)) && entry.Name() == "spec.yaml" {
		w.owned[rel] = true
		return nil
	}
	if filepath.Ext(rel) != ".go" {
		return nil
	}
	producer, err := codegen.ReadGeneratedProducer(path)
	if err != nil {
		return fmt.Errorf("classifying %s: %w", rel, err)
	}
	w.producers[rel] = producer
	if producer != codegen.ProducerNone {
		w.owned[rel] = true
	}
	return nil
}

// inventory finds generator-owned paths using filesystem and staged ownership.
//
// Example: deleted staged generated files remain in the output inventory.
func inventory(
	root string,
	indexRoot string,
	index map[string]bool,
) (map[string]bool, map[string]codegen.GeneratedProducer, error) {
	walker := inventoryWalker{
		root:      root,
		owned:     map[string]bool{"README.md": true},
		producers: make(map[string]codegen.GeneratedProducer),
	}
	if err := filepath.WalkDir(root, walker.visit); err != nil {
		return nil, nil, err
	}
	if index == nil {
		return walker.owned, walker.producers, nil
	}
	indexedOwners, err := indexedGenerated(indexRoot)
	if err != nil {
		return nil, nil, err
	}
	for path, owner := range indexedOwners {
		if current, exists := walker.producers[path]; exists && current != owner {
			return nil, nil, fmt.Errorf("generated owner of %s differs from its indexed owner", path)
		}
		walker.owned[path] = true
	}
	for path := range index {
		if strings.HasPrefix(path, "specs"+string(filepath.Separator)) && filepath.Base(path) == "spec.yaml" {
			walker.owned[path] = true
		}
		if strings.HasPrefix(path, "native_impls"+string(filepath.Separator)) && filepath.Ext(path) == ".go" {
			walker.owned[strings.TrimPrefix(path, "native_impls"+string(filepath.Separator))] = true
		}
	}
	return walker.owned, walker.producers, nil
}

// compareOwned compares the union of owned paths and reports untracked output.
//
// Example: a matching but untracked generated file is still reported.
func compareOwned(
	original string,
	generated string,
	owned map[string]bool,
	tracked map[string]bool,
) ([]string, error) {
	var problems []string
	for path := range owned {
		a, aErr := os.Lstat(filepath.Join(original, path))
		b, bErr := os.Lstat(filepath.Join(generated, path))
		if aErr != nil && !errors.Is(aErr, fs.ErrNotExist) {
			return nil, aErr
		}
		if bErr != nil && !errors.Is(bErr, fs.ErrNotExist) {
			return nil, bErr
		}
		if aErr != nil && bErr != nil {
			continue
		}
		if !tracked[path] {
			problems = append(problems, path+": not tracked")
		}
		if aErr != nil || bErr != nil {
			problems = append(problems, path+": added or deleted")
			continue
		}
		if a.Mode().Type() != b.Mode().Type() {
			problems = append(problems, path+": type changed")
			continue
		}
		if a.Mode().IsRegular() && (a.Mode()&executableBits != 0) != (b.Mode()&executableBits != 0) {
			problems = append(problems, path+": executable mode changed")
		}
		var left, right []byte
		var err error
		switch {
		case a.Mode()&os.ModeSymlink != 0:
			var x, y string
			x, err = os.Readlink(filepath.Join(original, path))
			if err != nil {
				return nil, err
			}
			y, err = os.Readlink(filepath.Join(generated, path))
			if err != nil {
				return nil, err
			}
			left, right = []byte(x), []byte(y)
		case a.Mode().IsRegular():
			left, err = os.ReadFile(filepath.Join(original, path))
			if err != nil {
				return nil, err
			}
			right, err = os.ReadFile(filepath.Join(generated, path))
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unsupported generated file type: %s", path)
		}
		if !bytes.Equal(left, right) {
			problems = append(problems, path+": content changed")
		}
	}
	sort.Strings(problems)
	return problems, nil
}
