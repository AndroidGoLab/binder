package recovery

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// controlReader supplies descriptive bytes to the sole declaration decoder.
// Both recognition and inspection readers bind controls to their owned directory namespace.
//
// Example: Inspect never substitutes pathname reads for its already opened root.
type controlReader interface {
	// ReadControl reads one bounded regular control or reports missing/uncertain data.
	//
	// Example: an unreadable local ignore remains an error, never permission to repair it.
	ReadControl(name string) ([]byte,error)
}

// pinnedControl retains an observed metadata inode and its original stat until inspection ends.
//
// Example: a replaced control cannot recycle its old inode while final validation runs.
type pinnedControl struct {
	name string
	entry *os.File
	identity os.FileInfo
}

// inspectionControlCount bounds the declaration-and-ignore pair without heap-backed bookkeeping.
//
// Example: each control is read once and remains pinned through the journal snapshot.
const inspectionControlCount=2

// pinnedControls binds every inspection control to the already opened root descriptor.
//
// Example: temporary replacement of the logical root cannot supply a foreign manifest or ignore.
type pinnedControls struct {
	root *os.File
	held [inspectionControlCount]pinnedControl
	count int
}

// ReadControl pins the actual control inode before opening any content and keeps that pin.
// A final symlink, special file, replaced identity, oversized file, or changed metadata
// is an error; no path-based fallback or content rewrite is performed.
//
// Example: a same-content foreign replacement cannot be silently adopted during inspection.
func (p *pinnedControls) ReadControl(name string) (_ []byte,result error) {
	if p.count==len(p.held) { return nil,errors.New("inspection control read scope exhausted") }
	entry,err:=pinEntry(p.root,name)
	if err!=nil { return nil,err }
	saved:=false
	// Failed acquisition closes its descriptor; successful pins survive until scope Close.
	defer func(){ if !saved { result=errors.Join(result,entry.Close()) } }()
	identity,err:=entry.Stat()
	if err!=nil { return nil,err }
	if !identity.Mode().IsRegular() { return nil,errors.Join(ErrPreimage,fmt.Errorf("inspection control %s is nonregular",name)) }
	data,err:=readPinnedControl(p.root,name,identity)
	if err!=nil { return nil,err }
	p.held[p.count]=pinnedControl{name:name,entry:entry,identity:identity}
	p.count++
	saved=true
	return data,nil
}

// Validate detects control replacement or metadata changes across the complete inspection scope.
// This is an observed consistency check, not a promise against future filesystem changes.
//
// Example: replacing a declaration after decode is detected before releasing its original pin.
func (p *pinnedControls) Validate() error {
	var errs []error
	for index:=range p.count {
		held:=p.held[index]
		current,err:=controlIdentity(p.root,held.name)
		original,statErr:=held.entry.Stat()
		if err!=nil || statErr!=nil {
			errs=append(errs,fmt.Errorf("inspection control %s final identity: %w",held.name,errors.Join(err,statErr)))
			continue
		}
		if !os.SameFile(held.identity,current) || !os.SameFile(held.identity,original) || held.identity.Size()!=original.Size() || held.identity.Mode()!=original.Mode() || !held.identity.ModTime().Equal(original.ModTime()) {
			errs=append(errs,errors.Join(ErrConflict,fmt.Errorf("inspection control %s changed before inspection completed",held.name)))
		}
	}
	return errors.Join(errs...)
}

// Close releases only the metadata descriptors acquired by this read-only control scope.
//
// Example: original and unknown replacement entries remain available for investigation.
func (p *pinnedControls) Close() error {
	var errs []error
	for index:=range p.count { errs=append(errs,p.held[index].entry.Close()) }
	p.count=0
	return errors.Join(errs...)
}

// readPinnedControl reads one root-relative control against a caller-held inode pin.
// The caller keeps the pin open, preventing inode recycling while this function checks
// the content fd and final name. No absolute or relative pathname reopening is used.
//
// Example: an original metadata pin rejects a same-byte replacement at the same leaf name.
func readPinnedControl(
	root *os.File,
	name string,
	expected os.FileInfo,
) (_ []byte,result error) {
	f,err:=openRegular(root,name)
	if err!=nil { return nil,err }
	// Read-only descriptor cleanup preserves all filesystem entries, including unexpected ones.
	defer func(){ result=errors.Join(result,f.Close()) }()
	before,err:=f.Stat()
	if err!=nil { return nil,err }
	if !os.SameFile(expected,before) { return nil,errors.Join(ErrConflict,fmt.Errorf("inspection control %s identity changed before read",name)) }
	data,err:=io.ReadAll(io.LimitReader(f,65537))
	if err!=nil { return nil,err }
	if len(data)>65536 { return nil,fmt.Errorf("inspection control %s exceeds read bound",name) }
	after,statErr:=f.Stat()
	current,nameErr:=controlIdentity(root,name)
	if statErr!=nil || nameErr!=nil { return nil,errors.Join(statErr,nameErr) }
	if !os.SameFile(expected,after) || !os.SameFile(expected,current) || before.Size()!=after.Size() || before.Mode()!=after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return nil,errors.Join(ErrConflict,fmt.Errorf("inspection control %s changed during read",name))
	}
	return data,nil
}

// decodeRecoveryManifest is the sole structural and semantic declaration decoder.
// The reader owns provenance: Inspect uses one pinned root for controls, entries,
// and journal; Recognize also pins its root and never reopens control pathnames.
// No decoded value grants replay, ownership, restoration, or retirement authority.
//
// Example: a copied valid declaration protects evidence without creating live custody.
func decodeRecoveryManifest(
	dir string,
	controls controlReader,
) (*manifest,error) {
	data,err:=controls.ReadControl(declarationName)
	if errors.Is(err,os.ErrNotExist) { return nil,nil }
	if err!=nil { return nil,fmt.Errorf("read declaration at %s: %w",dir,err) }
	var m manifest
	if err:=decodeWire(data,&m); err!=nil { return nil,fmt.Errorf("decode declaration at %s: %w",dir,err) }
	if m.Version!=manifestVersion || m.Directory!=filepath.Base(filepath.Clean(dir)) || !strings.HasPrefix(m.Directory,".binder-recovery-") { return nil,fmt.Errorf("claim at %s: invalid subtree identity",dir) }
	if err:=m.Intent.validate(); err!=nil { return nil,fmt.Errorf("claim at %s: %w",dir,err) }
	if !filepath.IsAbs(string(m.OriginalParent)) { return nil,fmt.Errorf("claim at %s: missing historical output parent",dir) }
	if err:=m.Publication.validate(); err!=nil { return nil,fmt.Errorf("claim at %s: %w",dir,err) }
	if err:=m.Intent.validatePublication(m.Publication,string(m.OriginalParent)); err!=nil { return nil,fmt.Errorf("claim at %s: %w",dir,err) }
	ignore,err:=controls.ReadControl(ignoreName)
	if err!=nil { return nil,fmt.Errorf("owned ignore at %s: %w",dir,err) }
	if !bytes.Equal(ignore,[]byte(ownedIgnoreContent)) { return nil,fmt.Errorf("owned ignore at %s changed; preserving subtree",dir) }
	return &m,nil
}
