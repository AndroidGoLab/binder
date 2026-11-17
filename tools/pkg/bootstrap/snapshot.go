package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/recovery"
)

// SnapshotMode selects the existing full-input or comparison-baseline namespace.
//
// Example: full inputs retain AOSP corpora while comparison baseline omits them.
type SnapshotMode int

// These are the two snapshot domains; neither implies original mutation authority.
//
// Example: ComparisonBaseline retains Go/spec.yaml/README comparison candidates.
const (
	FullInputs SnapshotMode = iota + 1
	ComparisonBaseline
)

// Snapshot staging permissions permit population before final directory sealing.
//
// Example: a source 0555 directory receives all children before becoming readonly.
const (
	snapshotStagingDirectoryMode fs.FileMode = 0700
)

// SnapshotEntry binds actual copied bytes/link targets without normalizing paths.
// Directory records do not assert a point-in-time source generation. Source and
// destination identities remain caller-held resources, not serialized authority.
//
// Example: Path and Link become base64 in a JSON snapshot-input record.
type SnapshotEntry struct {
	Path []byte
	Mode fs.FileMode
	Size int64
	SHA256 string
	Link []byte
}

// snapshotCopy owns the only full/baseline traversal and exclusion policy.
// Source directories stay pinned continuously from recognition through copying.
//
// Example: an ABA pathname replacement cannot change which children a held root reads.
type snapshotCopy struct {
	source *os.Root
	destination *os.Root
	destinationIdentity fs.FileInfo
	mode SnapshotMode
	records []SnapshotEntry
	buffer []byte
}

// CopySnapshot copies one complete input or comparison tree into an empty root.
// It never follows symlink directories, queries Git, interprets ownership markers,
// compiles project code, or cleans source data. The outer owner must establish
// disjoint filesystem/mount custody and no writable original aliases; ordinary
// pathname overlap and equal-root mistakes are rejected here as well.
// Dirty/ignored inputs remain inputs. Source changes can yield a contextual error;
// no cross-file point-in-time or uncoordinated-writer exclusion is promised.
// Partial destination data remains outer-owned on failure, never a successful copy.
//
// Example: call after the guard using a prebuilt recovery-aware bootstrap, then
// compile the checker only from this full snapshot at the original mapped cwd.
func CopySnapshot(
	source *os.Root,
	destination *os.Root,
	mode SnapshotMode,
) ([]SnapshotEntry, error) {
	if source == nil || destination == nil { return nil, errors.New("snapshot requires held source and destination roots") }
	if mode != FullInputs && mode != ComparisonBaseline { return nil, errors.New("unknown snapshot mode") }
	sourceIdentity, err := source.Stat(".")
	if err != nil { return nil, err }
	destinationIdentity, err := destination.Stat(".")
	if err != nil { return nil, err }
	if os.SameFile(sourceIdentity, destinationIdentity) { return nil, errors.New("snapshot roots refer to the same directory") }
	sourcePath, err := filepath.Abs(source.Name())
	if err != nil { return nil, err }
	destinationPath, err := filepath.Abs(destination.Name())
	if err != nil { return nil, err }
	sourceName, err := filepath.EvalSymlinks(sourcePath)
	if err != nil { return nil, err }
	destinationName, err := filepath.EvalSymlinks(destinationPath)
	if err != nil { return nil, err }
	if snapshotPathContains(sourceName, destinationName) || snapshotPathContains(destinationName, sourceName) { return nil, errors.New("snapshot source and destination paths overlap") }
	entries, err := fs.ReadDir(destination.FS(), ".")
	if err != nil { return nil, err }
	if len(entries) != 0 { return nil, errors.New("snapshot destination is not empty") }
	copy := snapshotCopy{source: source, destination: destination, destinationIdentity: destinationIdentity, mode: mode, buffer: make([]byte, 32*1024)}
	if err := copy.directory(source, destination, "", sourceIdentity); err != nil { return nil, err }
	return copy.records, nil
}

// InspectSnapshot records current input metadata and bytes without a destination.
// It shares the copy traversal, recovery checks and file domains. Full inspection
// validates targets; comparison inspection describes projected links without
// dereferencing intentionally omitted targets. Neither form grants target authority.
// The caller retains source custody; no immutable/cross-file generation is minted.
//
// Example: inspect postbuild private inputs without hiding legitimate go.sum edits.
func InspectSnapshot(
	source *os.Root,
	mode SnapshotMode,
) ([]SnapshotEntry, error) {
	if source == nil { return nil, errors.New("snapshot inspection requires a held source root") }
	if mode != FullInputs && mode != ComparisonBaseline { return nil, errors.New("unknown snapshot mode") }
	identity, err := source.Stat(".")
	if err != nil { return nil, err }
	inspection := snapshotCopy{source:source, mode:mode, buffer:make([]byte, 32*1024)}
	if err := inspection.directory(source, nil, "", identity); err != nil { return nil, err }
	return inspection.records, nil
}


// snapshotPathContains checks ordinary resolved-name ancestry without string prefixes.
// This is not a proof about arbitrary alternate bind mounts or inherited directory FDs.
//
// Example: /work/a does not contain its sibling /work/another.
func snapshotPathContains(
	root string,
	path string,
) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !filepath.IsAbs(relative) && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// snapshotExcluded owns all directory/artifact namespace exclusions in one place.
// It recognizes recovery only through the canonical declaration predicate.
//
// Example: an ordinary .binder-recovery-user directory is copied normally.
func snapshotExcluded(
	relative string,
	mode SnapshotMode,
) bool {
	if filepath.Base(relative) == ".git" { return true }
	slash := filepath.ToSlash(relative)
	switch slash {
	case "build", ".worktrees", "proofs/.lake":
		return true
	case "tools/pkg/3rdparty", "tools/pkg/3rdparty-api35":
		return mode == ComparisonBaseline
	default:
		return false
	}
}

// snapshotComparisonFile defines only the existing baseline file domain.
// It is not generated-file ownership or deletion policy.
//
// Example: specs/a/spec.yaml is a candidate, specs/a/other.yaml is not.
func snapshotComparisonFile(relative string) bool {
	return filepath.Ext(relative) == ".go" || relative == "README.md" || strings.HasPrefix(relative, "specs"+string(filepath.Separator)) && filepath.Base(relative) == "spec.yaml"
}

// checkDirectory uses the canonical bound predicate while the caller retains root.
// It checks both declaration semantics and logical binding against that same inode.
//
// Example: a recovery declaration appearing during an ordinary copy aborts, not hides data.
func checkSnapshotDirectory(
	root *os.Root,
	identity fs.FileInfo,
) (bool, error) {
	return recovery.RecognizeObserved(root.Name(), identity)
}

// directory enumerates and accesses children only through the continuously held root.
// Rechecking before each child prevents a newly declared cooperative recovery root
// from feeding payload to the copy; no source path is reopened as child custody.
//
// Example: a moved child directory cannot substitute a foreign namespace after recognition.
func (c *snapshotCopy) directory(
	source *os.Root,
	destination *os.Root,
	relative string,
	identity fs.FileInfo,
) error {
	retained, err := checkSnapshotDirectory(source, identity)
	if err != nil { return err }
	if retained { return errors.New("snapshot copy root is a declared recovery subtree") }
	entries, err := fs.ReadDir(source.FS(), ".")
	if err != nil { return err }
	for _, entry := range entries {
		name := entry.Name()
		local := name
		if relative != "" { local = relative+string(filepath.Separator)+name }
		if snapshotExcluded(local, c.mode) { continue }
		retained, err := checkSnapshotDirectory(source, identity)
		if err != nil { return err }
		if retained { return errors.New("snapshot source became a declared recovery subtree during copy") }
		info, err := source.Lstat(name)
		if err != nil { return err }
		if info.IsDir() {
			if err := c.childDirectory(source, destination, name, local, info); err != nil { return err }
			continue
		}
		if c.mode == ComparisonBaseline && !snapshotComparisonFile(local) { continue }
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			if err := c.link(source, destination, name, local, info); err != nil { return err }
		case info.Mode().IsRegular():
			record, skipped, err := c.regular(source, destination, name, local, info)
			if err != nil { return err }
			if !skipped { c.records = append(c.records, record) }
		default:
			return fmt.Errorf("unsupported snapshot input %q (%s)", local, info.Mode())
		}
	}
	retained, err = checkSnapshotDirectory(source, identity)
	if err != nil { return err }
	if retained { return errors.New("snapshot source became recovery before copy completed") }
	return nil
}

// childDirectory pins the child before recognition, then keeps it through recursion.
// A recognized recovery child is pruned BEFORE its destination or contents exist.
// Owned destinations stay writable through population, then record finalized mode.
//
// Example: broken retained links and special payload files are never opened.
func (c *snapshotCopy) childDirectory(
	source *os.Root,
	destination *os.Root,
	name string,
	relative string,
	info fs.FileInfo,
) (_err error) {
	child, err := source.OpenRoot(name)
	if err != nil { return err }
	defer closeSnapshotRoot(child, &_err)
	held, err := child.Stat(".")
	if err != nil { return err }
	if !os.SameFile(info, held) { return fmt.Errorf("snapshot source directory changed %q", relative) }
	if c.destinationIdentity != nil && os.SameFile(held, c.destinationIdentity) { return errors.New("snapshot source contains destination through an alternate path") }
	retained, err := checkSnapshotDirectory(child, held)
	if err != nil { return err }
	if retained { return nil }
	var output *os.Root
	if destination != nil {
		if err := destination.Mkdir(name, snapshotStagingDirectoryMode); err != nil { return err }
		// Creation observes umask; grant traversal only inside the owned copy.
		if err := destination.Chmod(name, snapshotStagingDirectoryMode); err != nil { return err }
		output, err = destination.OpenRoot(name)
		if err != nil { return err }
		defer closeSnapshotRoot(output, &_err)
	}
	recordIndex := len(c.records)
	c.records = append(c.records, SnapshotEntry{Path: []byte(relative)})
	if err := c.directory(child, output, relative, held); err != nil { return err }
	metadataRoot := child
	if output != nil {
		if err := output.Chmod(".", held.Mode().Perm()); err != nil { return err }
		metadataRoot = output
	}
	finalized, err := metadataRoot.Stat(".")
	if err != nil { return err }
	c.records[recordIndex].Mode = finalized.Mode()
	return nil
}

// link records the checked link inode and relative raw target without copying payload.
// Copy/full inspection validates actual target custody; comparison inspection only
// inventories the immutable projected link description, whose target may be absent.
//
// Example: native_impls source links remain inputs; verifier ownership is separate.
func (c *snapshotCopy) link(
	source *os.Root,
	destination *os.Root,
	name string,
	relative string,
	info fs.FileInfo,
) error {
	target, err := source.Readlink(name)
	if err != nil { return err }
	if target == "" || filepath.IsAbs(target) { return fmt.Errorf("empty or absolute source link %q cannot be isolated", relative) }
	if destination != nil || c.mode == FullInputs {
		if err := c.checkLinkTarget(relative, target); err != nil { return err }
	}
	current, err := source.Lstat(name)
	if err != nil { return err }
	if current.Mode()&os.ModeSymlink == 0 || !os.SameFile(info, current) { return fmt.Errorf("source link changed %q", relative) }
	currentTarget, err := source.Readlink(name)
	if err != nil { return err }
	if currentTarget != target { return fmt.Errorf("source link target changed %q", relative) }
	copied := current
	if destination != nil {
		if err := destination.Symlink(target, name); err != nil { return err }
		copied, err = destination.Lstat(name)
		if err != nil { return err }
	}
	c.records = append(c.records, SnapshotEntry{Path: []byte(relative), Mode: copied.Mode(), Link: []byte(target)})
	return nil
}

// regular preserves ordinary permissions and hashes one stream from the opened inode.
// Copy drops special source bits; inspection records actual current source mode.
// Root executable ELF omission is the existing artifact policy; actual selected
// tool preservation must be supplied by the common caller mapping, not guessed here.
//
// Example: a destination peer file is never truncated or overwritten.
func (c *snapshotCopy) regular(
	source *os.Root,
	destination *os.Root,
	name string,
	relative string,
	info fs.FileInfo,
) (_record SnapshotEntry, _skipped bool, _err error) {
	input, err := source.Open(name)
	if err != nil { return SnapshotEntry{}, false, err }
	defer closeSnapshotFile(input, &_err)
	opened, err := input.Stat()
	if err != nil { return SnapshotEntry{}, false, err }
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) { return SnapshotEntry{}, false, fmt.Errorf("source file inode changed %q", relative) }
	var prefix [4]byte
	n, err := io.ReadFull(input, prefix[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) { return SnapshotEntry{}, false, err }
	if c.mode == FullInputs && filepath.Dir(relative) == "." && info.Mode().Perm()&0111 != 0 && n == len(prefix) && string(prefix[:]) == "\x7fELF" { return SnapshotEntry{}, true, nil }
	var output *os.File
	if destination != nil {
		output, err = destination.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, opened.Mode().Perm())
		if err != nil { return SnapshotEntry{}, false, err }
		defer closeSnapshotFile(output, &_err)
		if err := output.Chmod(opened.Mode().Perm()); err != nil { return SnapshotEntry{}, false, err }
	}
	digest := sha256.New()
	if output != nil {
		if _, err := output.Write(prefix[:n]); err != nil { return SnapshotEntry{}, false, err }
	}
	// hash.Hash.Write never returns an error.
	_, _ = digest.Write(prefix[:n])
	tail, err := c.copyBytes(output, digest, input)
	if err != nil { return SnapshotEntry{}, false, err }
	after, err := input.Stat()
	if err != nil { return SnapshotEntry{}, false, err }
	current, err := source.Lstat(name)
	if err != nil { return SnapshotEntry{}, false, err }
	if !current.Mode().IsRegular() || !os.SameFile(info, current) || after.Size() != int64(n)+tail || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) { return SnapshotEntry{}, false, fmt.Errorf("source file changed during snapshot copy %q", relative) }
	copied := after
	if output != nil {
		copied, err = output.Stat()
		if err != nil { return SnapshotEntry{}, false, err }
	}
	return SnapshotEntry{Path: []byte(relative), Mode: copied.Mode(), Size: int64(n)+tail, SHA256: hex.EncodeToString(digest.Sum(nil))}, false, nil
}

// closeSnapshotRoot joins release errors without modifying either source or output.
//
// Example: partial copied inputs remain owned diagnostics after a failed close.
func closeSnapshotRoot(
	root *os.Root,
	result *error,
) {
	*result = errors.Join(*result, root.Close())
}

// closeSnapshotFile joins actual inode-handle release with the copy result.
//
// Example: a close failure cannot silently validate a copy.
func closeSnapshotFile(
	file *os.File,
	result *error,
) {
	*result = errors.Join(*result, file.Close())
}

// copyBytes streams regular input with one reusable buffer for the whole traversal.
// Separate writes avoid per-file multiwriter/copy-buffer allocation; hash.Write
// cannot fail, while file read/write errors remain explicit.
//
// Example: a large source tree does not allocate a fresh copy buffer per file.
func (c *snapshotCopy) copyBytes(
	output *os.File,
	digest hash.Hash,
	input *os.File,
) (int64, error) {
	var total int64
	for {
		n, readErr := input.Read(c.buffer)
		if n != 0 {
			if output != nil {
				written, writeErr := output.Write(c.buffer[:n])
				if writeErr != nil { return total, writeErr }
				if written != n { return total, io.ErrShortWrite }
			}
			_, _ = digest.Write(c.buffer[:n])
			total += int64(n)
		}
		if errors.Is(readErr, io.EOF) { return total, nil }
		if readErr != nil { return total, readErr }
	}
}
