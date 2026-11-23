package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ParentIndexCapture owns one actual selected-index lease and one frozen raw view.
// Handoff is borrowed actual directory custody; returned data must stay immutable.
// This is not a worktree epoch, source snapshot, owner approval or live clean plan.
// Methods are not concurrent; the owning runtime retains and releases it explicitly.
//
// Example: later sparse/owner work consumes Frozen without reopening original index.
type ParentIndexCapture struct {
	lease *SelectedIndexLease
	git OriginalGitContext
	frozen CapturedIndex
	handoff *os.Root
	handoffIdentity fs.FileInfo
	command NativeGoCommand
}

// DiscoverNativeGitContext queries actual selected Git through raw native transport.
// One raw response per field preserves embedded/trailing newline path bytes.
// Query data is not a lease or proof of arbitrary wrapper/config consistency.
//
// Example: first-wins duplicate GIT_INDEX_FILE reaches Git unchanged.
func DiscoverNativeGitContext(
	ctx context.Context,
	command NativeGoCommand,
) (OriginalGitContext, error) {
	var result OriginalGitContext
	queries := []struct { target *[]byte; args []string }{
		{&result.GitDir, []string{"--path-format=absolute", "--git-dir"}},
		{&result.CommonDir, []string{"--path-format=absolute", "--git-common-dir"}},
		{&result.IndexPath, []string{"--path-format=absolute", "--git-path", "index"}},
		{&result.WorkTreeRoot, []string{"--path-format=absolute", "--show-toplevel"}},
		{&result.Prefix, []string{"--show-prefix"}},
	}
	for _, query := range queries {
		args := append([]string{"rev-parse"}, query.args...)
		data, err := command.Output(ctx, args...)
		if err != nil { return result, fmt.Errorf("native Git context: %w", err) }
		value, err := metadataLine(data)
		if err != nil { return result, err }
		*query.target = []byte(value)
	}
	data, err := command.Output(ctx, "rev-parse", "--show-object-format=storage")
	if err != nil { return result, err }
	result.ObjectFormat, err = metadataLine(data)
	if err != nil { return result, err }
	for _, path := range [][]byte{result.GitDir,result.CommonDir,result.IndexPath,result.WorkTreeRoot} {
		if !filepath.IsAbs(string(path)) { return result, errors.New("native Git context path is not absolute") }
	}
	if _, err := indexDigest(nil, result.ObjectFormat); err != nil { return result, err }
	if err := validateNativeGitCWD(command.Caller, result); err != nil { return result, err }
	return result, nil
}

// validateNativeGitCWD binds reported worktree/prefix to the actual held caller cwd.
// Prefix alone or root inode alone is not accepted as arbitrary nested-cwd proof.
//
// Example: a linked worktree nested caller uses that worktree's real directory.
func validateNativeGitCWD(
	caller *NativeCaller,
	git OriginalGitContext,
) (result error) {
	if caller == nil { return errors.New("held native caller required for Git context") }
	caller.mu.Lock()
	defer caller.mu.Unlock()
	if caller.directory == nil { return errors.New("closed native caller for Git context") }
	worktree, err := os.OpenRoot(string(git.WorkTreeRoot))
	if err != nil { return err }
	defer closeNativeGitRoot(worktree, &result)
	prefix := string(git.Prefix)
	if prefix == "" { prefix = "." }
	if !filepath.IsLocal(prefix) { return errors.New("native Git prefix is not worktree-relative") }
	nested, err := worktree.OpenRoot(prefix)
	if err != nil { return err }
	defer closeNativeGitRoot(nested, &result)
	reported, err := nested.Stat(".")
	if err != nil { return err }
	actual, err := caller.directory.Stat()
	if err != nil { return err }
	if !os.SameFile(reported, actual) { return errors.New("native Git worktree/prefix differs from held caller cwd") }
	return nil
}

// closeNativeGitRoot joins the error from an actually owned context-query root.
//
// Example: no read-only root descriptor survives a failed nested identity check.
func closeNativeGitRoot(root *os.Root, result *error) {
	*result = errors.Join(*result, root.Close())
}

// CaptureParentIndex acquires the actual cooperating selected-index lock and calls
// CaptureRawIndex exactly once, retaining exact shared split dependency/merged flags.
// The caller admits original lock/escrow effects AFTER effective input guards and
// keeps its actual native resources and private handoff alive. No missing-index
// empty-view fabrication, HEAD fallback, fresh ls-files or retry is performed.
//
// Example: an alternate selected index is frozen without touching gitDir/index bytes.
func CaptureParentIndex(
	ctx context.Context,
	command NativeGoCommand,
	handoff *os.Root,
) (_ *ParentIndexCapture, result error) {
	if command.Caller == nil || handoff == nil { return nil, errors.New("parent index capture requires actual caller and handoff roots") }
	identity, err := handoff.Stat(".")
	if err != nil { return nil, err }
	git, err := DiscoverNativeGitContext(ctx, command)
	if err != nil { return nil, err }
	lease, err := AcquireDiscoveredIndex(command.Caller.Environment(), command.Caller.PhysicalCWD(), git)
	if err != nil { return nil, err }
	capture := &ParentIndexCapture{lease:lease, git:git, handoff:handoff, handoffIdentity:identity}
	// Retain the SAME actual caller/tool and descriptor layout for dependent
	// sparse/blob reads. Files is immutable borrowed descriptor custody, not a
	// reconstructed stdio-only environment or authority from queried metadata.
	capture.command = command
	capture.command.Files = append([]*os.File(nil), command.Files...)
	defer closeFailedParentIndex(capture, &result)
	if err := capture.Validate(); err != nil { return nil, err }
	// Keep raw output relative to the ACTUAL borrowed root, never Root.Name as
	// write authority. This native backend requires real procfs descriptor access.
	outputDirectory, err := handoff.Open(".")
	if err != nil { return nil, err }
	defer closeNativeIndexDirectory(outputDirectory, &result)
	outputPath := fmt.Sprintf("/proc/self/fd/%d", outputDirectory.Fd())
	outputIdentity, err := os.Stat(outputPath)
	if err != nil { return nil, err }
	if !os.SameFile(identity, outputIdentity) { return nil, errors.New("parent index output descriptor binding differs") }
	capture.frozen, err = CaptureRawIndex(lease.IndexPath(), string(git.GitDir), outputPath, git.ObjectFormat)
	if err != nil { return nil, fmt.Errorf("capturing selected parent index: %w", err) }
	capture.git.IndexDevice = capture.frozen.Device
	capture.git.IndexInode = capture.frozen.Inode
	if err := capture.Validate(); err != nil { return nil, err }
	return capture, nil
}

// closeNativeIndexDirectory closes only the actually opened raw-output directory.
//
// Example: a capture failure releases the output FD before releasing its own lease.
func closeNativeIndexDirectory(directory *os.File, result *error) {
	*result = errors.Join(*result, directory.Close())
}

// closeFailedParentIndex releases only the actual lease after unsuccessful capture.
// Partial private raw bytes remain owned evidence; no recursive cleanup is inferred.
//
// Example: a foreign replacement lock remains preserved by SelectedIndexLease.Close.
func closeFailedParentIndex(
	capture *ParentIndexCapture,
	result *error,
) {
	if *result != nil { *result = errors.Join(*result, capture.Close()) }
}

// Context returns descriptive original Git paths and actual captured index identity.
// Byte slices are borrowed immutable data, never publication or directory authority.
//
// Example: Git-reported alias spelling remains distinct from SelectedIndexPath.
func (c *ParentIndexCapture) Context() OriginalGitContext { return c.git }

// Frozen exposes the SAME captured generation including shared raw view and flags.
// Its slice-backed data must remain immutable; sparse expansion/objects/owners are
// separate later operations and must not be fabricated from these raw entries.
//
// Example: SharedView is the already parsed exact shared dependency, not a new query.
func (c *ParentIndexCapture) Frozen() CapturedIndex { return c.frozen }

// SelectedIndexPath returns the actual Git-compatible resolved lock/capture target.
//
// Example: a selected symlink's Git-reported path is not mistaken for another lock.
func (c *ParentIndexCapture) SelectedIndexPath() string {
	if c.lease == nil { return "" }
	return c.lease.IndexPath()
}

// Validate checks actual live lease and private directory binding, not source epoch.
// It does not reopen original index or relabel a hash as protection from writers
// ignoring the cooperating lock. Handoff data is not a live publication capability.
//
// Example: renamed handoff/root or removed/foreign lock stops later capture work.
func (c *ParentIndexCapture) Validate() error {
	if c.lease == nil { return errors.New("parent index lease is closed") }
	if err := c.lease.Validate(); err != nil { return err }
	held, err := c.handoff.Stat(".")
	if err != nil { return err }
	named, err := os.Stat(c.handoff.Name())
	if err != nil { return err }
	if !os.SameFile(c.handoffIdentity, held) || !os.SameFile(held, named) { return errors.New("parent index handoff directory binding changed") }
	return nil
}

// Close releases this capture's actual selected-index lease exactly once.
// Borrowed handoff/caller resources and private/user bytes are never deleted.
//
// Example: release before a REAL original clean independently acquires fresh authority.
func (c *ParentIndexCapture) Close() error {
	if c.lease == nil { return nil }
	lease := c.lease
	c.lease = nil
	return lease.Close()
}
