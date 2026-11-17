// Package recovery retains displaced output in explicitly declared private custody.
// Recognition protects evidence from walkers; it never authorizes replay or cleanup.
// There is deliberately no OpenCustody, recursive removal, or automatic replay API.
package recovery

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// declarationName identifies a claim, not a directory-name exclusion policy.
//
// Example: a directory without this file remains ordinary walker input.
const declarationName = ".binder-recovery.json"

// Producer is a canonical owner supplied by the producer's own classifier.
//
// Example: an AIDL consumer consistently supplies "aidl".
type Producer string

// Action distinguishes initially absent creation from replacement and removal.
//
// Example: a raced-away replacement never becomes creation.
type Action int

const (
	// Create publishes only to an initially absent destination without capture.
	//
	// Example: a new generated file has no preimage.
	Create Action = iota + 1
	// Replace captures and validates existing output before publishing new output.
	//
	// Example: regeneration retains the displaced inode.
	Replace
	// Remove captures and validates output without publishing another inode.
	//
	// Example: cleaning generated output retains its recoverable preimage.
	Remove
)

// IndexKind distinguishes explicit standalone operation from index-bound review.
//
// Example: a standalone generator records NoSelectedIndex rather than inventing an index.
type IndexKind int

const (
	// NoSelectedIndex records the approving owner's explicit uncoordinated context.
	//
	// Example: generation outside a Git checkout uses this context.
	NoSelectedIndex IndexKind = iota + 1
	// ExactIndex binds approval to a caller-validated index fingerprint.
	//
	// Example: an adoption checker supplies its reviewed index digest.
	ExactIndex
)

// IndexEvidence records caller-validated context, never an inferred permission.
//
// Example: ExactIndex includes the fingerprint checked by the approving consumer.
type IndexEvidence struct {
	Kind IndexKind
	Digest [32]byte
}

// OwnerApproval records explicit owner consent to one unmarked preimage operation.
// It is descriptive evidence: the caller must establish actual approval and validate
// index state before Declare; the recovery layer never manufactures that consent.
//
// Example: native adoption binds an owner, path, action, producer, and exact bytes.
type OwnerApproval struct {
	Owner string
	Producer Producer
	Path string
	Parent string
	Action Action
	Preimage [32]byte
	Index IndexEvidence
}

// Declaration is immutable operation intent copied into live and durable custody.
// Path is a single basename relative to the pinned output parent. Preimage is nil
// exactly for Create. Unknown output ownership cannot be inferred from its digest.
//
// Example: Replace carries a canonical producer and the reviewed old-file digest.
type Declaration struct {
	Producer Producer
	Path string
	Action Action
	Preimage *[32]byte
	Approval *OwnerApproval
}

// manifest identifies exactly one declared subtree, not its parent or siblings.
//
// Example: a copied valid manifest protects evidence but grants no live handle.
type manifest struct {
	Version int
	Directory string
	Intent Declaration
	Publication PublicationEvidence
	OriginalParent []byte
}

var (
	// ErrUnsupported means this host or filesystem lacks a required safe primitive.
	//
	// Example: unsupported atomic no-replace rename never falls back to os.Rename.
	ErrUnsupported = errors.New("required recovery primitive unsupported")
	// ErrConflict means a public pathname already exists and has been preserved.
	//
	// Example: publication retains staged bytes rather than clobbering a peer.
	ErrConflict = errors.New("recovery pathname conflict")
	// ErrPreimage means captured content or type differs from the declared preimage.
	//
	// Example: a raced-in symlink is restored without being followed.
	ErrPreimage = errors.New("captured preimage mismatch")
	// ErrOwner means canonical classification or explicit adoption does not authorize output.
	//
	// Example: matching bytes owned by another generator remain untouched.
	ErrOwner = errors.New("captured producer mismatch")
)

// RetentionError exposes retained evidence alongside primary and cleanup failures.
// The location is descriptive and may become stale after an external ancestor rename;
// live operations remain anchored to directory handles, not this display string.
//
// Example: errors.Is finds ErrConflict while Retained identifies recoverable evidence.
type RetentionError struct {
	Retained string
	Err error
}

// Error reports the primary error and retained location.
//
// Example: a conflict includes the directory to preserve for manual reconciliation.
func (e *RetentionError) Error() string { return fmt.Sprintf("%v; custody originally declared at %s (pathname may have moved)", e.Err, e.Retained) }

// Unwrap preserves typed primary and cleanup error inspection.
//
// Example: errors.Is(err, ErrPreimage) still works after a failed restore.
func (e *RetentionError) Unwrap() error { return e.Err }

// Custody owns one pinned parent, private directory, and append-only crash journal.
// Its mutex serializes the journal and filesystem transitions as one invariant.
// Close retains everything; no persisted manifest can reconstruct this authority.
//
// Example: a launcher keeps the handle until its producer finishes or aborts.
type Custody struct {
	mu sync.Mutex
	parent *os.File
	parentPath string
	parentIdentity os.FileInfo
	directory *os.File
	journal *os.File
	location string
	intent Declaration
	sequence int
	captured *Captured
	validated bool
	staged bool
	published bool
	closed bool
	poison error
	ignoreIdentity os.FileInfo
	declarationIdentity os.FileInfo
	declarationDigest [32]byte
	observedIdentity os.FileInfo
}

// Captured refers to the actual displaced inode under a live custody handle.
// Unexported state prevents forged capture or validation results.
//
// Example: a consumer classifies ReadRegular bytes before calling Validate.
type Captured struct {
	custody *Custody
	restored bool
	reviewed *[32]byte
	entry *os.File
	identity os.FileInfo
}

// validate rejects ambiguous operation and approval states before any mutation.
//
// Example: Replace without a digest cannot silently become Create.
func (d Declaration) validate() error {
	if d.Producer == "" { return errors.New("producer required") }
	if err:=outputBasename(d.Path); err!=nil { return err }
	switch d.Action {
	case Create:
		if d.Preimage != nil || d.Approval != nil { return errors.New("creation cannot carry a preimage or adoption approval") }
	case Replace, Remove:
		if d.Preimage == nil { return errors.New("capture requires an exact preimage") }
	default:
		return errors.New("unknown recovery action")
	}
	if a := d.Approval; a != nil {
		if !filepath.IsAbs(a.Parent) { return errors.New("approval requires its exact absolute output parent") }
		if a.Owner == "" || a.Producer != d.Producer || a.Path != d.Path || a.Action != d.Action || a.Preimage != *d.Preimage {
			return errors.New("owner approval does not bind this operation")
		}
		switch a.Index.Kind {
		case NoSelectedIndex:
			if a.Index.Digest != ([32]byte{}) { return errors.New("standalone approval cannot claim index state") }
		case ExactIndex:
			if a.Index.Digest == ([32]byte{}) { return errors.New("index-bound approval requires index evidence") }
		default:
			return errors.New("approval requires explicit index or standalone context")
		}
	}
	return nil
}

// Declare exclusively creates fresh same-filesystem custody under a pinned parent.
// Declaration data and its directory entry are synced before capture is possible.
// Failures preserve any created directory and expose its location; slots are never reused.
//
// Example: a standalone producer needs no Git repository to retain displaced output.
func Declare(
	parent string,
	d Declaration,
	scope *PublicationScope,
) (*Custody, error) {
	return DeclareIn(parent, ".", d, scope)
}

// DeclareIn creates missing output-parent components relative to an existing root,
// using anchored no-follow operations rather than pathname-based MkdirAll.
// Newly created public directories use 0755 before umask; private custody uses 0700.
// Errors preserve all existing content and every already-created directory.
//
// Example: a producer publishes nested new output without traversing directory symlinks.
func DeclareIn(
	root string,
	relativeParent string,
	d Declaration,
	scope *PublicationScope,
) (*Custody, error) {
	if err := d.validate(); err != nil { return nil, err }
	if _,err:=scope.relativeParent(filepath.Join(root,relativeParent)); err!=nil { return nil,err }
	p, err := openOutputParent(root, relativeParent)
	if err != nil { return nil, err }
	parent, err := filepath.Abs(filepath.Join(root, relativeParent))
	if err != nil { return nil, errors.Join(err, p.Close()) }
	return declareAt(p,parent,d,scope)
}

// declareAt consumes an owned pinned-parent descriptor and creates fresh custody.
// All callers establish immutable intent and logical parent binding before mutation.
//
// Example: an Observation duplicates its original parent instead of reopening a stale path.
func declareAt(
	p *os.File,
	parent string,
	d Declaration,
	scope *PublicationScope,
) (_ *Custody, result error) {
	if err:=d.validate(); err!=nil { return nil,errors.Join(err,p.Close()) }
	if _,err:=scope.relativeParent(parent); err!=nil { return nil,errors.Join(err,p.Close()) }
	if err:=d.validatePublication(scope.evidence,parent); err!=nil { return nil,errors.Join(err,p.Close()) }
	if d.Preimage != nil { copy := *d.Preimage; d.Preimage = &copy }
	if d.Approval != nil { copy := *d.Approval; d.Approval = &copy }
	identity, err := p.Stat()
	if err != nil { return nil, errors.Join(err, p.Close()) }
	c := &Custody{parent:p, parentPath:parent, parentIdentity:identity, intent:d}
	// Failed declarations release handles but retain all created evidence.
	defer func() {
		if result != nil { result = errors.Join(result, c.Close()) }
	}()
	if err := c.checkParent(); err != nil { return nil, c.failure(err) }
	name := ""
	// allocationAttempts bounds improbable random or filesystem collisions.
	//
	// Example: existing or tracked-deleted slots are never adopted or unstaged.
	const allocationAttempts = 32
	for range allocationAttempts {
		var random [16]byte
		if _,err:=rand.Read(random[:]); err!=nil { return nil,err }
		candidate := ".binder-recovery-"+hex.EncodeToString(random[:])
		allowed,err:=scope.allows(parent,candidate)
		if err!=nil { return nil,err }
		if !allowed { continue }
		err=makeDirectory(p,candidate,0700)
		if errors.Is(err,os.ErrExist) { continue }
		if err!=nil { return nil,c.failure(err) }
		name=candidate
		break
	}
	if name=="" { return nil,c.failure(errors.Join(ErrConflict,errors.New("fresh untracked custody slot allocation exhausted"))) }
	c.location = filepath.Join(parent,name)
	c.directory, err = openChildDirectory(p, name)
	if err != nil { return nil, c.failure(err) }
	if err:=writeExclusive(c.directory,ignoreName,[]byte(ownedIgnoreContent),0400); err!=nil { return nil,c.failure(err) }
	data, err := json.Marshal(manifest{Version:manifestVersion, Directory:name, Intent:d, Publication:scope.evidence, OriginalParent:[]byte(parent)})
	if err != nil { return nil, c.failure(err) }
	if len(data)>65536 { return nil,c.failure(errors.New("declaration exceeds recognition bound")) }
	if err := writeExclusive(c.directory, declarationName, data, 0400); err != nil { return nil, c.failure(err) }
	c.declarationDigest=sha256.Sum256(data)
	c.ignoreIdentity,err=controlIdentity(c.directory,ignoreName)
	if err!=nil { return nil,c.failure(err) }
	c.declarationIdentity,err=controlIdentity(c.directory,declarationName)
	if err!=nil { return nil,c.failure(err) }
	if err := errors.Join(c.directory.Sync(), p.Sync()); err != nil { return nil, c.failure(err) }
	c.journal, err = openExclusive(c.directory, "journal", 0600)
	if err != nil { return nil, c.failure(err) }
	if err := c.directory.Sync(); err != nil { return nil, c.failure(err) }
	if err := c.record("RESULT", "DECLARE", nil); err != nil { return nil, c.failure(err) }
	if err := c.checkParent(); err != nil { return nil, c.failure(err) }
	return c, nil
}

// Retained returns the original display location, never a replay capability.
//
// Example: an error report tells the user where evidence was first retained.
func (c *Custody) Retained() string { return c.location }

// failure attaches the retained location to an error without hiding its identity.
//
// Example: a syscall conflict remains inspectable with errors.Is.
func (c *Custody) failure(err error) error { return &RetentionError{Retained:c.location, Err:err} }

// ready refuses all new mutation after a partial journal or filesystem durability error.
//
// Example: a failed RESULT sync leaves evidence for manual reconciliation, not retry.
func (c *Custody) ready() error {
	if c.closed { return errors.New("custody closed") }
	if c.poison!=nil { return c.poison }
	if err:=c.checkControls(); err!=nil { c.poison=err; return err }
	return nil
}

// record writes length-and-digest framed JSON INTENT/RESULT records, then fsyncs.
// A truncated final frame is evidence of an interrupted transition, never replay
// authority. There is intentionally no reader that converts frames to operations.
//
// Example: durable CAPTURE INTENT precedes moving a public inode into custody.
func (c *Custody) record(
	phase string,
	operation string,
	operationErr error,
) error {
	c.sequence++
	text := ""
	if operationErr != nil { text = operationErr.Error() }
	data, err := json.Marshal(JournalRecord{Sequence:c.sequence,Phase:phase,Operation:operation,Path:[]byte(c.intent.Path),Error:text})
	if err != nil { c.poison = err; return err }
	digest := sha256.Sum256(data)
	frame := []byte(fmt.Sprintf("%08x %x %s\n", len(data), digest, data))
	written, writeErr := c.journal.Write(frame)
	if written != len(frame) { writeErr = errors.Join(writeErr, io.ErrShortWrite) }
	err = errors.Join(writeErr, c.journal.Sync())
	if err != nil { c.poison = err }
	return err
}

// move records and performs one anchored no-replace inode transfer.
// Both directories are synced before recording a successful RESULT. Any failure
// poisons custody because callers must not guess whether a durable transition occurred.
//
// Example: publication never uses clobbering rename as a fallback.
func (c *Custody) move(
	operation string,
	from *os.File,
	source string,
	to *os.File,
	target string,
) error {
	if err := c.checkParent(); err != nil { c.poison = err; return c.failure(err) }
	if err := c.record("INTENT", operation, nil); err != nil { return c.failure(err) }
	moveErr := renameNoReplace(from, source, to, target)
	if moveErr == nil { moveErr = errors.Join(from.Sync(), to.Sync(), c.checkParent()) }
	resultErr := c.record("RESULT", operation, moveErr)
	if err := errors.Join(moveErr, resultErr); err != nil {
		c.poison = err
		return c.failure(err)
	}
	return nil
}

// Capture moves the actual current inode without following its final component.
// It does not classify before moving and never treats ENOENT as creation permission.
// A successful capture remains recoverable even if classification later fails.
// Already-open descriptors may continue writing the retained inode off the public
// pathname. Validation is point-in-time evidence, never proof that writers stopped.
//
// Example: a raced-in symlink or directory is retained intact for validation/restore.
func (c *Custody) Capture() (*Captured, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil { return nil, c.failure(err) }
	if c.intent.Action == Create || c.captured != nil { return nil, c.failure(errors.New("capture not permitted in this state")) }
	if err := c.move("CAPTURE", c.parent, c.intent.Path, c.directory, "captured"); err != nil { return nil, err }
	entry, err := pinEntry(c.directory, "captured")
	if err != nil { c.poison = err; return nil, c.failure(err) }
	identity, err := entry.Stat()
	if err != nil { c.poison = err; return nil, c.failure(errors.Join(err, entry.Close())) }
	captured := &Captured{custody:c, entry:entry, identity:identity}
	c.captured = captured
	if c.observedIdentity!=nil && !os.SameFile(c.observedIdentity,identity) {
		mismatch:=errors.Join(ErrConflict,ErrPreimage,errors.New("captured inode differs from observed preimage"))
		return nil,c.failure(errors.Join(mismatch,captured.restore()))
	}
	return captured, nil
}

// readRegular opens a captured inode without following links or blocking on FIFOs.
//
// Example: classification can read regular source but cannot traverse captured links.
func (c *Custody) readRegular() ([]byte, error) {
	f, err := openRegular(c.directory, "captured")
	if err != nil { return nil, err }
	identity, statErr := f.Stat()
	if statErr != nil || !os.SameFile(c.captured.identity, identity) {
		return nil, errors.Join(ErrPreimage, statErr, f.Close())
	}
	data, readErr := io.ReadAll(f)
	return data, errors.Join(readErr, f.Close())
}

// ReadRegular returns captured source bytes for the consumer's canonical classifier.
//
// Example: codegen.ClassifyGenerated runs on these bytes, not the old public path.
func (s *Captured) ReadRegular() ([]byte, error) {
	c := s.custody
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil { return nil, c.failure(err) }
	if s.restored { return nil, c.failure(errors.New("capture already restored")) }
	data, err := c.readRegular()
	if err != nil { return nil, c.failure(err) }
	digest := sha256.Sum256(data)
	s.reviewed = &digest
	return data, nil
}

// Validate binds captured bytes and the canonical observed owner to declared intent.
// Only explicit path/action/preimage/context-bound approval permits unmarked output.
// Mismatch restores the actual inode with no-replace; a peer-created public name
// remains intact and all failures retain evidence rather than deleting anything.
//
// Example: identical bytes from another producer do not authorize replacement.
func (s *Captured) Validate(observed Producer) error {
	c := s.custody
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil { return c.failure(err) }
	if s.restored || c.validated { return c.failure(errors.New("capture validation already resolved")) }
	data, readErr := c.readRegular()
	var mismatch error
	switch {
	case readErr != nil:
		mismatch = errors.Join(ErrPreimage, readErr)
	case sha256.Sum256(data) != *c.intent.Preimage:
		mismatch = ErrPreimage
	case s.reviewed == nil || *s.reviewed != *c.intent.Preimage:
		mismatch = errors.Join(ErrOwner, errors.New("classify bytes from ReadRegular before validation"))
	case observed == c.intent.Producer:
	case observed == "" && c.intent.Approval != nil:
	default:
		mismatch = ErrOwner
	}
	if mismatch != nil {
		if err:=c.record("RESULT","VALIDATE",mismatch); err!=nil { return c.failure(errors.Join(ErrConflict,mismatch,err)) }
		return c.failure(errors.Join(ErrConflict,mismatch,s.restore()))
	}
	if err := c.record("RESULT", "VALIDATE", nil); err != nil { return c.failure(err) }
	c.validated = true
	return nil
}

// restore moves the retained inode back only when the public basename is absent.
//
// Example: a mismatch restores a link itself, not its referent.
func (s *Captured) restore() error {
	c := s.custody
	current, err := pinEntry(c.directory, "captured")
	if err != nil { return c.failure(err) }
	identity, statErr := current.Stat()
	closeErr := current.Close()
	if statErr != nil || closeErr != nil || !os.SameFile(s.identity, identity) {
		return c.failure(errors.Join(ErrPreimage, statErr, closeErr))
	}
	if err := c.move("RESTORE", c.directory, "captured", c.parent, c.intent.Path); err != nil { return err }
	s.restored = true
	c.validated = false
	return nil
}

// RestoreNoReplace explicitly restores a captured inode without overwriting peers.
//
// Example: a consumer classification failure returns its displaced input intact.
func (s *Captured) RestoreNoReplace() error {
	c := s.custody
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil { return c.failure(err) }
	if s.restored || c.published { return c.failure(errors.New("restore not permitted in this state")) }
	return s.restore()
}

// Stage writes, closes, and syncs a complete new file exclusively in private custody.
//
// Example: publication cannot expose partially generated source bytes.
func (c *Custody) Stage(
	data []byte,
	mode os.FileMode,
) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil { return c.failure(err) }
	if c.intent.Action == Remove || c.staged || c.published || mode & ^os.FileMode(0777) != 0 {
		return c.failure(errors.New("staging not permitted in this state or mode"))
	}
	if err := c.record("INTENT", "STAGE", nil); err != nil { return c.failure(err) }
	writeErr := writeExclusive(c.directory, "staged", data, mode)
	if writeErr == nil { writeErr = c.directory.Sync() }
	err := errors.Join(writeErr, c.record("RESULT", "STAGE", writeErr))
	if err != nil { c.poison = err; return c.failure(err) }
	c.staged = true
	return nil
}

// PublishNoReplace atomically publishes staged output only under live authority.
// A raced public destination remains untouched; old and new inodes stay retained.
//
// Example: Replace requires successful captured owner/preimage validation first.
func (c *Custody) PublishNoReplace() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ready(); err != nil { return c.failure(err) }
	if !c.staged || c.published || c.intent.Action == Remove || (c.intent.Action == Replace && !c.validated) {
		return c.failure(errors.New("publication not permitted in this state"))
	}
	if err := c.move("PUBLISH", c.directory, "staged", c.parent, c.intent.Path); err != nil { return err }
	c.published = true
	return nil
}

// Close releases only owned descriptors, retaining every declaration and artifact.
// It does not erase journal evidence, replay interrupted operations, or clean a tree.
//
// Example: launcher snapshot cleanup cannot silently dispose of publisher custody.
func (c *Custody) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed { return nil }
	c.closed = true
	var errs []error
	if c.journal != nil { errs = append(errs, c.journal.Close()) }
	if c.captured != nil { errs = append(errs, c.captured.entry.Close()) }
	if c.directory != nil { errs = append(errs, c.directory.Close()) }
	if c.parent != nil { errs = append(errs, c.parent.Close()) }
	return errors.Join(errs...)
}

// writeExclusive durably closes newly created bytes without replacing any entry.
//
// Example: failed writes leave their partial inode retained rather than deleting it.
func writeExclusive(
	dir *os.File,
	name string,
	data []byte,
	mode os.FileMode,
) error {
	f, err := openExclusive(dir, name, mode)
	if err != nil { return err }
	n, writeErr := f.Write(data)
	if n != len(data) { writeErr = errors.Join(writeErr, io.ErrShortWrite) }
	return errors.Join(writeErr, f.Sync(), f.Close())
}

// openOutputParent pins an existing root and safely creates local child directories.
// It never follows symlinks or reuses a foreign non-directory entry. Each newly
// created entry is synced before descending; no unrelated path is removed on error.
//
// Example: nested generation avoids any unanchored MkdirAll before declaration.
func openOutputParent(
	root string,
	relative string,
) (_ *os.File, result error) {
	if !filepath.IsLocal(relative) {
		return nil, errors.New("output parent must be a local relative path")
	}
	current, err := openDirectory(root)
	if err != nil { return nil, err }
	// Error paths release only handles; created public directories remain intact.
	defer func() {
		if result != nil { result = errors.Join(result, current.Close()) }
	}()
	for _, component := range strings.Split(filepath.ToSlash(filepath.Clean(relative)), "/") {
		if component == "." { continue }
		next, openErr := openChildDirectory(current, component)
		if errors.Is(openErr, os.ErrNotExist) {
			mkdirErr := makeDirectory(current, component, 0755)
			if mkdirErr != nil && !errors.Is(mkdirErr, os.ErrExist) { return nil, mkdirErr }
			if err := current.Sync(); err != nil { return nil, err }
			next, openErr = openChildDirectory(current, component)
		}
		if openErr != nil { return nil, openErr }
		previous := current
		current = next
		if err := previous.Close(); err != nil { return nil, err }
	}
	return current, nil
}

// DeclarePath creates custody for a full output pathname without unanchored MkdirAll.
// It discovers the nearest existing real directory without mutation, then opens and
// revalidates every ancestor through DeclareIn before creating missing components.
// This candidate rejects symlink ancestors, including in-tree aliases; callers must
// not claim compatibility with symlink-aware output policies without separate review.
//
// Example: standalone generation can create an absent output root and nested parents.
func DeclarePath(
	path string,
	d Declaration,
	scope *PublicationScope,
) (*Custody, error) {
	if err := d.validate(); err != nil { return nil, err }
	absolute, err := filepath.Abs(path)
	if err != nil { return nil, err }
	if filepath.Base(absolute) != d.Path { return nil, errors.New("declaration basename does not match output path") }
	parent := filepath.Dir(absolute)
	existing := parent
	for {
		info, err := os.Lstat(existing)
		switch {
		case err == nil:
			if !info.IsDir() { return nil, fmt.Errorf("output ancestor %s is not a real directory", existing) }
			relative, err := filepath.Rel(existing, parent)
			if err != nil { return nil, err }
			return DeclareIn(existing, relative, d, scope)
		case errors.Is(err, os.ErrNotExist):
			next := filepath.Dir(existing)
			if next == existing { return nil, fmt.Errorf("no existing output ancestor: %w", err) }
			existing = next
		default:
			return nil, err
		}
	}
}

// checkParent detects an observed loss of the requested logical parent binding.
// A pinned fd preserves the old directory object, not its continued place in the
// project tree. Before/after checks do not promise immunity to a later rename.
//
// Example: a moved parent yields a contextual conflict, never a successful stale-path claim.
func (c *Custody) checkParent() error {
	return checkParentBinding(c.parentPath,c.parentIdentity)
}
