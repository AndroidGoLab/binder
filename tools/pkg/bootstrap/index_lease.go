package bootstrap

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// IndexLeaseError reports preserved lock metadata after an incomplete rollback.
// RetainedPath is the last bound pathname, not discovery or replay authority.
//
// Example: a concurrent foreign lock is retained rather than silently unlinked.
type IndexLeaseError struct {
	Cause error
	RetainedPath string
}

// Error identifies rollback failure and the last bound preserved metadata path.
//
// Example: an owner can report conflict without deleting somebody else's lock.
func (e *IndexLeaseError) Error() string { return fmt.Sprintf("%v; preserved lock metadata at last bound path %q", e.Cause, e.RetainedPath) }

// Unwrap retains the underlying filesystem or ownership conflict.
//
// Example: errors.Is still identifies a failed no-clobber restoration.
func (e *IndexLeaseError) Unwrap() error { return e.Cause }

// SelectedIndexLease owns an actual Git-protocol index.lock, not a claim string.
// It excludes cooperating writers of this resolved selected index only. It is
// not a worktree lock, global Git lock, other-index lock, source snapshot or
// protection against actors removing locks/ignoring the Git protocol.
// Methods are not concurrent; the runtime owner retains it through Declare.
//
// Example: acquire before original index capture, release after durable own ignore.
type SelectedIndexLease struct {
	selectedPath string
	indexPath string
	parentPath string
	parent *os.Root
	parentIdentity os.FileInfo
	lock *os.File
	lockIdentity os.FileInfo
	lockName string
	escrow string
	closed bool
}

// gitLockTarget follows at most five final symlinks, matching Git lockfile.c.
// Parent components are resolved by the kernel, not lexically cleaned before
// following links. Unlike Git's best effort, unknown readlink errors fail closed.
// Longer final chains fail explicitly because equivalent aliases may lock other
// intermediate names; no universal alias exclusion is asserted.
//
// Example: a relative symlink to a not-yet-existing index still has a lock target.
func gitLockTarget(selected string) (string, error) {
	if !filepath.IsAbs(selected) || strings.IndexByte(selected, 0) >= 0 { return "", errors.New("selected index path must be absolute") }
	current := selected
	for range 5 {
		link, err := os.Readlink(current)
		switch {
		case err == nil:
			if filepath.IsAbs(link) { current = link; continue }
			slash := strings.LastIndexByte(current, '/')
			current = current[:slash+1]+link
		case errors.Is(err, syscall.EINVAL), errors.Is(err, os.ErrNotExist):
			return current, nil
		default:
			return "", err
		}
	}
	_, err := os.Readlink(current)
	switch {
	case err == nil:
		return "", errors.New("selected index symlink chain exceeds Git lock alias guarantee")
	case errors.Is(err, syscall.EINVAL), errors.Is(err, os.ErrNotExist):
	default:
		return "", err
	}
	return current, nil
}

// AcquireSelectedIndex takes an actual exclusive lock without modifying index bytes.
// It never retries, steals stale locks, commits/renames a new index, or uses PID/age
// as authority. Live effects are one empty index.lock and one owned escrow directory
// beside that selected index. The runtime owner must admit these original-metadata
// effects after the input guard and keep the handle through index-scoped Declare.
//
// Example: ordinary Git add on the same selected index fails while this lease lives.
func AcquireSelectedIndex(selected string) (*SelectedIndexLease, error) {
	target, err := gitLockTarget(selected)
	if err != nil { return nil, err }
	slash := strings.LastIndexByte(target, '/')
	if slash < 0 || slash == len(target)-1 { return nil, errors.New("selected index has no file basename") }
	parentPath, err := filepath.EvalSymlinks(target[:slash+1])
	if err != nil { return nil, err }
	name := target[slash+1:]
	if name == "." || name == ".." { return nil, errors.New("selected index basename is not a file") }
	parent, err := os.OpenRoot(parentPath)
	if err != nil { return nil, err }
	parentIdentity, err := parent.Stat(".")
	if err != nil { return nil, errors.Join(err, parent.Close()) }
	lockName := name+".lock"
	lock, err := parent.OpenFile(lockName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil { return nil, errors.Join(err, parent.Close()) }
	identity, err := lock.Stat()
	if err != nil { return nil, errors.Join(&IndexLeaseError{Cause: err, RetainedPath: filepath.Join(parentPath, lockName)}, lock.Close(), parent.Close()) }
	lease := &SelectedIndexLease{selectedPath: selected, indexPath: filepath.Join(parentPath, name), parentPath: parentPath, parent: parent, parentIdentity: parentIdentity, lock: lock, lockIdentity: identity, lockName: lockName}
	var entropy [20]byte
	if _, err := rand.Read(entropy[:]); err != nil { return nil, errors.Join(&IndexLeaseError{Cause: err, RetainedPath: lease.indexPath+".lock"}, lock.Close(), parent.Close()) }
	lease.escrow = ".binder-index-lease."+hex.EncodeToString(entropy[:])
	if err := parent.Mkdir(lease.escrow, 0700); err != nil { return nil, errors.Join(&IndexLeaseError{Cause: err, RetainedPath: lease.indexPath+".lock"}, lock.Close(), parent.Close()) }
	if err := lease.Validate(); err != nil { return nil, errors.Join(err, lease.Close()) }
	return lease, nil
}

// IndexPath returns the actual resolved target whose Git lock is retained.
// It does not imply the index exists or grant access to another selected index.
//
// Example: CaptureRawIndex uses this exact path instead of guessed gitDir/index.
func (l *SelectedIndexLease) IndexPath() string { return l.indexPath }

// Validate checks current selected alias, parent binding and actual lock inode.
// It observes a live cooperative lock, not an atomic worktree or source hold.
//
// Example: a removed/replaced lock stops publication before a new recovery slot.
func (l *SelectedIndexLease) Validate() error {
	if l.closed { return errors.New("selected-index lease is closed") }
	target, err := gitLockTarget(l.selectedPath)
	if err != nil { return err }
	slash := strings.LastIndexByte(target, '/')
	if slash < 0 || target[slash+1:]+".lock" != l.lockName { return errors.New("selected index alias changed") }
	currentParent, err := os.Stat(target[:slash+1])
	if err != nil { return err }
	if !os.SameFile(currentParent, l.parentIdentity) { return errors.New("selected index parent binding changed") }
	currentLock, err := l.parent.Lstat(l.lockName)
	if err != nil { return err }
	if !currentLock.Mode().IsRegular() || !os.SameFile(currentLock, l.lockIdentity) { return errors.New("selected index lock was replaced") }
	return nil
}

// Close atomically escrows the current lock before checking ownership and removing.
// A foreign replacement is never unlinked: restore by exclusive hardlink if the
// public name is free, otherwise preserve it in the owned escrow and report it.
// The private escrow has exclusive owner custody; no other legitimate actor writes
// its fixed slot. It is not a marker granting original-output cleanup authority.
// Original index bytes are never committed or removed. Empty owned escrow alone
// is removed, never unknown contents or recursive metadata trees.
//
// Example: replacement between validation and cleanup cannot become foreign deletion.
func (l *SelectedIndexLease) Close() error {
	if l.closed { return errors.New("selected-index lease already closed") }
	bindingErr := l.Validate()
	l.closed = true
	slot := l.escrow+"/lock"
	moveErr := l.parent.Rename(l.lockName, slot)
	if moveErr != nil { return errors.Join(bindingErr, moveErr, l.parent.Remove(l.escrow), l.lock.Close(), l.parent.Close()) }
	moved, statErr := l.parent.Lstat(slot)
	var rollbackErr error
	slotRemoved := false
	if statErr == nil && moved.Mode().IsRegular() && os.SameFile(moved, l.lockIdentity) {
		rollbackErr = l.parent.Remove(slot)
		slotRemoved = rollbackErr == nil
	} else {
		conflict := errors.Join(errors.New("selected index lock replaced before rollback"), statErr)
		if restoreErr := l.parent.Link(slot, l.lockName); restoreErr != nil {
			rollbackErr = &IndexLeaseError{Cause: errors.Join(conflict, restoreErr), RetainedPath: filepath.Join(l.parentPath, slot)}
		} else {
			removeErr := l.parent.Remove(slot)
			slotRemoved = removeErr == nil
			rollbackErr = errors.Join(conflict, removeErr)
		}
	}
	if slotRemoved { rollbackErr = errors.Join(rollbackErr, l.parent.Remove(l.escrow)) }
	return errors.Join(bindingErr, rollbackErr, l.lock.Close(), l.parent.Close())
}
