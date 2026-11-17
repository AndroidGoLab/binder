package recovery

import (
	"errors"
	"fmt"
	"os"
	"runtime"
)

// recognitionScope owns one directory binding before classifying any control.
// Exactly one of directory or metadataRoot is populated by the platform constructor.
// The metadata-only form can prove rooted absence but explicitly cannot read claims
// without an implemented no-follow primitive; it never falls back to pathname reads.
//
// Example: root ABA cannot substitute a missing or foreign claim for the pinned original.
type recognitionScope struct {
	dir string
	directory *os.File
	metadataRoot *os.Root
	identity os.FileInfo
	controls pinnedControls
	closed bool
}

// openRecognitionScope acquires directory custody before checking its logical name.
// Go's js/plan9 Root implementations do not track directories across rename and are
// explicitly unsupported rather than being treated as safe absence observations.
//
// Example: a temporary replacement during acquisition yields conflict or a consistently pinned root.
func openRecognitionScope(dir string) (_ *recognitionScope,result error) {
	if runtime.GOOS=="js" || runtime.GOOS=="plan9" { return nil,errors.Join(ErrUnsupported,errors.New("recognition requires directory custody across rename")) }
	scope,err:=newRecognitionScope(dir)
	if err!=nil { return nil,err }
	scope.dir=dir
	// Failed acquisition releases only descriptors, never controls or ordinary content.
	defer func(){ if result!=nil { result=errors.Join(result,scope.Close()) } }()
	scope.identity,err=scope.heldIdentity()
	if err!=nil { return nil,err }
	if !scope.identity.IsDir() { return nil,fmt.Errorf("recognize %s: not a real directory",dir) }
	scope.controls.root=scope.directory
	if err:=scope.Validate(); err!=nil { return nil,err }
	return scope,nil
}

// heldIdentity reads metadata from the owned directory handle, never its pathname.
//
// Example: the ordinary-directory branch still observes one fixed root on supported Go hosts.
func (r *recognitionScope) heldIdentity() (os.FileInfo,error) {
	switch {
	case r.directory!=nil:
		return r.directory.Stat()
	case r.metadataRoot!=nil:
		return r.metadataRoot.Stat(".")
	default:
		return nil,os.ErrInvalid
	}
}

// ReadControl classifies absence through the held namespace, then uses a real no-follow reader.
// Unsupported platforms can report ordinary missing claims but cannot silently treat
// unreadable claimed roots as ordinary. Special-file and symlink claims are errors.
//
// Example: Linux uses pinned metadata/content descriptors; other claimed hosts return ErrUnsupported.
func (r *recognitionScope) ReadControl(name string) ([]byte,error) {
	if r.closed { return nil,os.ErrClosed }
	switch {
	case r.directory!=nil:
		return r.controls.ReadControl(name)
	case r.metadataRoot!=nil:
		info,err:=r.metadataRoot.Lstat(name)
		if err!=nil { return nil,err }
		if !info.Mode().IsRegular() { return nil,errors.Join(ErrPreimage,fmt.Errorf("recognition control %s is nonregular",name)) }
		return nil,errors.Join(ErrUnsupported,fmt.Errorf("rooted no-follow claim reads unavailable for %s",r.dir))
	default:
		return nil,os.ErrInvalid
	}
}

// Validate checks held marker identities and the observed logical directory binding.
// The directory is already pinned, so ABA cannot mix control namespaces even when
// the final pathname returns to the original object. Later changes remain outside this observation.
//
// Example: an unrestored root movement is a contextual conflict, never false absence.
func (r *recognitionScope) Validate() error {
	if r.closed { return os.ErrClosed }
	current,bindingErr:=os.Lstat(r.dir)
	controlErr:=r.controls.Validate()
	if bindingErr!=nil || !current.IsDir() || !os.SameFile(r.identity,current) {
		return errors.Join(ErrConflict,fmt.Errorf("recognition root binding changed or unknown: %s",r.dir),bindingErr,controlErr)
	}
	return controlErr
}

// Close releases the directory and any marker pins without changing filesystem entries.
//
// Example: a copied foreign declaration remains protected data, never reopened authority.
func (r *recognitionScope) Close() error {
	if r.closed { return nil }
	r.closed=true
	var errs []error
	errs=append(errs,r.controls.Close())
	if r.directory!=nil { errs=append(errs,r.directory.Close()) }
	if r.metadataRoot!=nil { errs=append(errs,r.metadataRoot.Close()) }
	return errors.Join(errs...)
}

// Recognize classifies only an exact declared subtree using one pinned directory namespace.
// Missing claims mean ordinary content; malformed, nonregular, changed, and unsupported
// claims return errors so callers preserve rather than descend uncertain recovery data.
// This predicate never grants replay, output ownership, restoration, or cleanup authority.
//
// Example: pre-copy and producer walkers share this predicate before descending into a subtree.
func Recognize(dir string) (bool,error) {
	return recognizeDirectory(dir,nil)
}

// RecognizeObserved binds canonical recognition to a directory already held by the caller.
// The caller must retain and use that same directory custody through its copying or
// traversal work; metadata alone does not prevent inode recycling or authorize replay.
// Mismatched, missing, or non-directory identities are errors before control decoding.
//
// Example: a snapshot walker passes heldRoot.Stat(".") and copies only through heldRoot.
func RecognizeObserved(
	dir string,
	expected os.FileInfo,
) (bool,error) {
	if expected==nil || !expected.IsDir() { return false,errors.Join(ErrConflict,errors.New("walker-held directory identity required")) }
	return recognizeDirectory(dir,expected)
}

// recognizeDirectory shares one root-acquisition, declaration, and validation policy.
//
// Example: a bound walker and an unbound classifier use the same decoder and host support.
func recognizeDirectory(
	dir string,
	expected os.FileInfo,
) (recognized bool,result error) {
	scope,err:=openRecognitionScope(dir)
	if err!=nil { return false,err }
	// Keep all pins through final validation, including errors, then release descriptors only.
	defer func(){
		result=errors.Join(result,scope.Validate(),scope.Close())
		if result!=nil { recognized=false }
	}()
	if expected!=nil && !os.SameFile(scope.identity,expected) {
		return false,errors.Join(ErrConflict,fmt.Errorf("recognition directory differs from caller-held root: %s",dir))
	}
	m,err:=decodeRecoveryManifest(scope.dir,scope)
	return m!=nil,err
}
