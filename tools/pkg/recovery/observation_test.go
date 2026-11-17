package recovery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestObservedPreimageUsesAnchoredIdentity binds capture to the actual observed inode.
//
// Example: replacing a pathname with equal bytes cannot silently substitute another inode.
func TestObservedPreimageUsesAnchoredIdentity(t *testing.T) {
	t.Parallel()
	supported(t)
	root:=t.TempDir()
	path:=filepath.Join(root,"out.go")
	if err:=os.WriteFile(path,[]byte("old"),0600); err!=nil { t.Fatal(err) }
	observation,err:=Observe(root,"out.go")
	if err!=nil { t.Fatal(err) }
	// Observation cleanup never removes source or retained files.
	defer func(){ if err:=observation.Close(); err!=nil { t.Error(err) } }()
	data,err:=observation.ReadRegular()
	if err!=nil || string(data)!="old" { t.Fatalf("preimage %q %v",data,err) }
	digest:=observation.Digest()
	c,err:=observation.Declare(Declaration{Producer:"aidl",Path:"out.go",Action:Replace,Preimage:&digest},standaloneTest(t,root))
	if err!=nil { t.Fatal(err) }
	// Closing custody retains its immutable declaration and any displaced inode.
	defer func(){ if err:=c.Close(); err!=nil { t.Error(err) } }()
	if err:=os.Rename(path,filepath.Join(root,"original")); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(path,[]byte("old"),0600); err!=nil { t.Fatal(err) }
	if _,err:=c.Capture(); !errors.Is(err,ErrConflict) { t.Fatalf("equal-byte inode swap accepted: %v",err) }
	peer,err:=os.ReadFile(path)
	if err!=nil || string(peer)!="old" { t.Fatalf("raced replacement not restored: %q %v",peer,err) }
	original,err:=os.ReadFile(filepath.Join(root,"original"))
	if err!=nil || string(original)!="old" { t.Fatalf("observed inode lost: %q %v",original,err) }
}

// TestObservationDoesNotFollowFinalSymlink prevents outside-tree preimage reads.
//
// Example: an aliased target remains a symlink and supplies no regular preimage.
func TestObservationDoesNotFollowFinalSymlink(t *testing.T) {
	t.Parallel()
	supported(t)
	root:=t.TempDir()
	outside:=filepath.Join(t.TempDir(),"private")
	if err:=os.WriteFile(outside,[]byte("outside"),0600); err!=nil { t.Fatal(err) }
	if err:=os.Symlink(outside,filepath.Join(root,"out.go")); err!=nil { t.Fatal(err) }
	o,err:=Observe(root,"out.go")
	if err!=nil { t.Fatal(err) }
	// Release metadata-only observation without deleting the unexpected link.
	defer func(){ if err:=o.Close(); err!=nil { t.Error(err) } }()
	if _,err:=o.ReadRegular(); err==nil { t.Fatal("symlink supplied preimage bytes") }
	if _,err:=os.Readlink(filepath.Join(root,"out.go")); err!=nil { t.Fatal(err) }
}

// TestObservationRejectsMovedParentBeforeDeclaration preserves replacement subtrees.
//
// Example: stale logical paths cannot redirect custody creation into a new directory.
func TestObservationRejectsMovedParentBeforeDeclaration(t *testing.T) {
	t.Parallel()
	supported(t)
	base:=t.TempDir()
	root:=filepath.Join(base,"parent")
	if err:=os.Mkdir(root,0700); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(root,"out.go"),[]byte("old"),0600); err!=nil { t.Fatal(err) }
	o,err:=Observe(root,"out.go")
	if err!=nil { t.Fatal(err) }
	// Observation handles remain anchored, but never claim the old logical binding persists.
	defer func(){ if err:=o.Close(); err!=nil { t.Error(err) } }()
	if _,err:=o.ReadRegular(); err!=nil { t.Fatal(err) }
	digest:=o.Digest()
	if err:=os.Rename(root,filepath.Join(base,"moved")); err!=nil { t.Fatal(err) }
	if err:=os.Mkdir(root,0700); err!=nil { t.Fatal(err) }
	if _,err:=o.Declare(Declaration{Producer:"aidl",Path:"out.go",Action:Replace,Preimage:&digest},standaloneTest(t,base)); !errors.Is(err,ErrConflict) { t.Fatalf("changed parent accepted: %v",err) }
	entries,err:=os.ReadDir(root)
	if err!=nil || len(entries)!=0 { t.Fatalf("replacement parent mutated: %v %v",entries,err) }
}

// TestRemoveRetainsWritesFromAlreadyOpenDescriptor makes off-path writer semantics explicit.
//
// Example: a removed generated pathname stays absent while a prior writer updates the retained inode.
func TestRemoveRetainsWritesFromAlreadyOpenDescriptor(t *testing.T) {
	t.Parallel()
	supported(t)
	root:=t.TempDir()
	path:=filepath.Join(root,"out.go")
	if err:=os.WriteFile(path,[]byte("old"),0600); err!=nil { t.Fatal(err) }
	writer,err:=os.OpenFile(path,os.O_WRONLY|os.O_APPEND,0)
	if err!=nil { t.Fatal(err) }
	// Keep the real existing writer open across capture and validation, then release it.
	defer func(){ if err:=writer.Close(); err!=nil { t.Error(err) } }()
	o,err:=Observe(root,"out.go")
	if err!=nil { t.Fatal(err) }
	// Observation closure never disposes the independently owned retained inode.
	defer func(){ if err:=o.Close(); err!=nil { t.Error(err) } }()
	if _,err:=o.ReadRegular(); err!=nil { t.Fatal(err) }
	digest:=o.Digest()
	c,err:=o.Declare(Declaration{Producer:"aidl",Path:"out.go",Action:Remove,Preimage:&digest},standaloneTest(t,root))
	if err!=nil { t.Fatal(err) }
	// Close releases the live custodian but leaves declaration, journal, and captured file.
	defer func(){ if err:=c.Close(); err!=nil { t.Error(err) } }()
	captured,err:=c.Capture()
	if err!=nil { t.Fatal(err) }
	if _,err:=captured.ReadRegular(); err!=nil { t.Fatal(err) }
	if err:=captured.Validate("aidl"); err!=nil { t.Fatal(err) }
	if _,err:=writer.Write([]byte("-late")); err!=nil { t.Fatal(err) }
	if err:=c.Close(); err!=nil { t.Fatal(err) }
	if _,err:=os.Lstat(path); !errors.Is(err,os.ErrNotExist) { t.Fatalf("removed path reappeared: %v",err) }
	data,err:=os.ReadFile(filepath.Join(c.Retained(),"captured"))
	if err!=nil || string(data)!="old-late" { t.Fatalf("off-path writer data lost: %q %v",data,err) }
	inspection,err:=Inspect(c.Retained())
	if err!=nil || inspection.Declaration.Action!=Remove { t.Fatalf("removal evidence inaccessible: %+v %v",inspection,err) }
}

// TestObservationSameFileUsesPinnedInodeNotBytesOrPath preserves native source aliases.
//
// Example: an opened native source and observed output hardlink compare equal after source rename.
func TestObservationSameFileUsesPinnedInodeNotBytesOrPath(t *testing.T) {
	t.Parallel()
	supported(t)
	root:=t.TempDir()
	sourcePath:=filepath.Join(root,"native.go")
	data:=[]byte("same source bytes")
	if err:=os.WriteFile(sourcePath,data,0600); err!=nil { t.Fatal(err) }
	source,err:=os.Open(sourcePath)
	if err!=nil { t.Fatal(err) }
	// Keep source custody while checking inode aliases, never reopening its changing pathname.
	defer func(){ if err:=source.Close(); err!=nil { t.Error(err) } }()
	pinned,err:=source.Stat()
	if err!=nil { t.Fatal(err) }
	if err:=os.Link(sourcePath,filepath.Join(root,"out.go")); err!=nil { t.Fatal(err) }
	o,err:=Observe(root,"out.go")
	if err!=nil { t.Fatal(err) }
	// Observation descriptor cleanup never unlinks either alias.
	defer func(){ if err:=o.Close(); err!=nil { t.Error(err) } }()
	if !o.SameFile(pinned) { t.Fatal("actual source alias not recognized") }
	otherPath:=filepath.Join(root,"equal.go")
	if err:=os.WriteFile(otherPath,data,0600); err!=nil { t.Fatal(err) }
	other,err:=os.Stat(otherPath)
	if err!=nil { t.Fatal(err) }
	if o.SameFile(other) { t.Fatal("equal bytes treated as inode identity") }
	if err:=os.Rename(sourcePath,filepath.Join(root,"moved-native.go")); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(sourcePath,data,0600); err!=nil { t.Fatal(err) }
	replacement,err:=os.Stat(sourcePath)
	if err!=nil { t.Fatal(err) }
	if o.SameFile(replacement) || !o.SameFile(pinned) { t.Fatal("changing source pathname substituted for pinned source") }
	if o.SameFile(nil) { t.Fatal("missing source metadata treated as an alias") }
	if err:=o.Close(); err!=nil { t.Fatal(err) }
	if o.SameFile(pinned) { t.Fatal("closed observation supplied a live identity comparison") }
	content,err:=os.ReadFile(filepath.Join(root,"out.go"))
	if err!=nil || string(content)!=string(data) { t.Fatalf("identity comparison changed output: %q %v",content,err) }
}
