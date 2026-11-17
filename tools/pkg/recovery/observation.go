package recovery

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Observation holds read-only inode and parent custody for a preimage decision.
// It is not serializable permission or replay authority. Its mutex binds descriptor
// lifetime, latest read digest, and the later declaration to one observed source.
//
// Example: a producer classifies no-follow bytes before declaring Replace intent.
type Observation struct {
	mu sync.Mutex
	parent *os.File
	entry *os.File
	parentPath string
	name string
	parentIdentity os.FileInfo
	identity os.FileInfo
	digest [32]byte
	read bool
	closed bool
}

// outputBasename rejects traversal and aliased operation names in one place.
//
// Example: both observations and declarations require one exact output basename.
func outputBasename(name string) error {
	if name=="" || name=="." || name==".." || strings.ContainsAny(name,"/\\\x00") { return errors.New("single output basename required") }
	return nil
}

// checkParentBinding distinguishes a pinned old directory from its logical pathname.
// Before/after observations detect changes; they do not promise against future moves.
//
// Example: a replaced parent yields conflict without writing into its replacement.
func checkParentBinding(
	path string,
	identity os.FileInfo,
) error {
	current,err:=os.Lstat(path)
	if err!=nil || !current.IsDir() || !os.SameFile(identity,current) {
		return errors.Join(ErrConflict,fmt.Errorf("requested output parent binding changed or unknown: %s",path),err)
	}
	return nil
}

// Observe pins an existing parent and actual final inode without following links.
// It never creates directories or reads special-file content. Missing paths remain
// errors, not inferred creation authority. Parent symlink support is intentionally
// still an unresolved limitation of this candidate's no-follow backend.
//
// Example: unexpected links can be inspected as nonregular without reading their targets.
func Observe(
	parent string,
	name string,
) (_ *Observation,result error) {
	if err:=outputBasename(name); err!=nil { return nil,err }
	absolute,err:=filepath.Abs(parent)
	if err!=nil { return nil,err }
	p,err:=openDirectory(absolute)
	if err!=nil { return nil,err }
	o:=&Observation{parent:p,parentPath:absolute,name:name}
	// Failed observations release only owned descriptors, never filesystem entries.
	defer func(){ if result!=nil { result=errors.Join(result,o.Close()) } }()
	o.parentIdentity,err=p.Stat()
	if err!=nil { return nil,err }
	o.entry,err=pinEntry(p,name)
	if err!=nil { return nil,err }
	o.identity,err=o.entry.Stat()
	if err!=nil { return nil,err }
	if err:=checkParentBinding(absolute,o.parentIdentity); err!=nil { return nil,err }
	return o,nil
}

// ReadRegular reads only the pinned observed inode through an anchored no-follow open.
// It verifies final-name identity before and after reading and records the returned
// bytes' digest. Another inode, even with equal bytes, cannot replace this observation.
//
// Example: canonical ownership classification never uses Lstat followed by pathname ReadFile.
func (o *Observation) ReadRegular() ([]byte,error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed { return nil,os.ErrClosed }
	if err:=checkParentBinding(o.parentPath,o.parentIdentity); err!=nil { return nil,err }
	f,err:=openRegular(o.parent,o.name)
	if err!=nil { return nil,err }
	identity,statErr:=f.Stat()
	if statErr!=nil || !os.SameFile(o.identity,identity) { return nil,errors.Join(ErrConflict,ErrPreimage,statErr,f.Close()) }
	data,readErr:=io.ReadAll(f)
	if err:=errors.Join(readErr,f.Close()); err!=nil { return nil,err }
	current,err:=controlIdentity(o.parent,o.name)
	if err!=nil || !os.SameFile(o.identity,current) { return nil,errors.Join(ErrConflict,ErrPreimage,err) }
	if err:=checkParentBinding(o.parentPath,o.parentIdentity); err!=nil { return nil,err }
	o.digest=sha256.Sum256(data)
	o.read=true
	return data,nil
}

// Digest returns the last successful ReadRegular digest, not ownership permission.
// Calling it before a successful read violates the method's explicit precondition.
//
// Example: a caller supplies this digest as Declaration.Preimage after classification.
func (o *Observation) Digest() [32]byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.read { panic("ReadRegular required before observation Digest") }
	return o.digest
}

// SameFile compares the observed inode with metadata from a caller-pinned file.
// It does not follow either pathname, compare content, revalidate current name
// bindings, or grant publication authority. Closed observations compare false.
//
// Example: a native publisher checks sourceFD.Stat before Declare while keeping sourceFD open.
func (o *Observation) SameFile(info os.FileInfo) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.closed && os.SameFile(o.identity,info)
}

// Declare binds Replace/Remove intent to an observed preimage and its original parent.
// A duplicate of the original parent fd is consumed by live custody; the logical
// parent pathname is never reopened as a substitute. Capture will compare the actual
// displaced inode with this observation and restore mismatches only with no-replace.
//
// Example: equal-byte pathname substitution cannot bypass a reviewed adoption decision.
func (o *Observation) Declare(
	d Declaration,
	scope *PublicationScope,
) (*Custody,error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed { return nil,os.ErrClosed }
	if !o.read || d.Path!=o.name || d.Action==Create || d.Preimage==nil || *d.Preimage!=o.digest { return nil,errors.Join(ErrConflict,ErrPreimage,errors.New("declaration does not bind observed preimage")) }
	if err:=d.validate(); err!=nil { return nil,err }
	if err:=checkParentBinding(o.parentPath,o.parentIdentity); err!=nil { return nil,err }
	current,err:=controlIdentity(o.parent,o.name)
	if err!=nil || !os.SameFile(o.identity,current) { return nil,errors.Join(ErrConflict,ErrPreimage,err) }
	parent,err:=openChildDirectory(o.parent,".")
	if err!=nil { return nil,err }
	c,err:=declareAt(parent,o.parentPath,d,scope)
	if err!=nil { return nil,err }
	c.observedIdentity=o.identity
	return c,nil
}

// Close releases read-only observation descriptors and never modifies any entry.
//
// Example: closing an observation does not invalidate a custody handle with its own parent fd.
func (o *Observation) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed { return nil }
	o.closed=true
	var errs []error
	if o.entry!=nil { errs=append(errs,o.entry.Close()) }
	if o.parent!=nil { errs=append(errs,o.parent.Close()) }
	return errors.Join(errs...)
}
