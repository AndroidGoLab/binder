package recovery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenedInspectionCannotMixDirectoryABA models replacement and restoration deterministically.
// It exercises the opened-root helper called by Inspect, not a timing loop or global hook.
//
// Example: a temporary foreign root at the same pathname cannot supply another producer's manifest.
func TestOpenedInspectionCannotMixDirectoryABA(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	if err:=c.Stage([]byte("original payload"),0600); err!=nil { t.Fatal(err) }
	if err:=c.Close(); err!=nil { t.Fatal(err) }
	dir:=c.Retained()
	root,err:=os.Open(dir)
	if err!=nil { t.Fatal(err) }
	// Keep original directory custody across both pathname replacements.
	defer func(){ if err:=root.Close(); err!=nil { t.Error(err) } }()
	identity,err:=root.Stat()
	if err!=nil { t.Fatal(err) }
	data,err:=os.ReadFile(filepath.Join(dir,declarationName))
	if err!=nil { t.Fatal(err) }
	var foreign manifest
	if err:=json.Unmarshal(data,&foreign); err!=nil { t.Fatal(err) }
	foreign.Intent.Producer="foreign"
	data,err=json.Marshal(foreign)
	if err!=nil { t.Fatal(err) }
	saved:=dir+"-saved"
	if err:=os.Rename(dir,saved); err!=nil { t.Fatal(err) }
	if err:=os.Mkdir(dir,0700); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,declarationName),data,0400); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,ignoreName),[]byte(ownedIgnoreContent),0400); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,"foreign-entry"),[]byte("foreign payload"),0600); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,"journal"),[]byte("foreign journal"),0600); err!=nil { t.Fatal(err) }
	inspection,inspectionErr:=inspectOpened(root,dir)
	foreignLocation:=dir+"-foreign"
	if err:=os.Rename(dir,foreignLocation); err!=nil { t.Fatal(err) }
	if err:=os.Rename(saved,dir); err!=nil { t.Fatal(err) }
	after,err:=os.Lstat(dir)
	if err!=nil || !os.SameFile(identity,after) { t.Fatalf("ABA restoration not established: %v",err) }
	if inspectionErr!=nil { t.Fatal(inspectionErr) }
	if inspection.Declaration.Producer!="aidl" || len(inspection.Journal)==0 { t.Fatalf("foreign control mixed with pinned journal: %+v",inspection) }
	foundStaged:=false
	for _,entry:=range inspection.Entries {
		if entry.Name=="foreign-entry" { t.Fatal("foreign entries mixed into original inspection") }
		if entry.Name=="staged" { foundStaged=true }
	}
	if !foundStaged { t.Fatal("original retained slot omitted") }
	data,err=os.ReadFile(filepath.Join(foreignLocation,"journal"))
	if err!=nil || string(data)!="foreign journal" { t.Fatalf("foreign evidence changed: %q %v",data,err) }
}

// TestPinnedControlRejectsReplacedIdentity preserves equivalent but foreign control bytes.
//
// Example: a same-content replacement between metadata custody and content open cannot be adopted.
func TestPinnedControlRejectsReplacedIdentity(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	root,err:=os.Open(c.Retained())
	if err!=nil { t.Fatal(err) }
	// Root custody outlives the deterministic control-file replacement.
	defer func(){ if err:=root.Close(); err!=nil { t.Error(err) } }()
	original,err:=pinEntry(root,ignoreName)
	if err!=nil { t.Fatal(err) }
	// Pin the original inode so its identity cannot be recycled during comparison.
	defer func(){ if err:=original.Close(); err!=nil { t.Error(err) } }()
	identity,err:=original.Stat()
	if err!=nil { t.Fatal(err) }
	path:=filepath.Join(c.Retained(),ignoreName)
	if err:=os.Rename(path,path+"-original"); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(path,[]byte(ownedIgnoreContent),0400); err!=nil { t.Fatal(err) }
	if _,err:=readPinnedControl(root,ignoreName,identity); !errors.Is(err,ErrConflict) { t.Fatalf("replacement control accepted: %v",err) }
	data,err:=os.ReadFile(path)
	if err!=nil || string(data)!=ownedIgnoreContent { t.Fatalf("foreign replacement changed: %q %v",data,err) }
}

// TestPinnedControlsNeverFollowFinalSymlink preserves the link and its outside target.
//
// Example: an exact-content external ignore cannot replace an owned regular control file.
func TestPinnedControlsNeverFollowFinalSymlink(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	outside:=filepath.Join(t.TempDir(),"outside-ignore")
	if err:=os.WriteFile(outside,[]byte(ownedIgnoreContent),0600); err!=nil { t.Fatal(err) }
	path:=filepath.Join(c.Retained(),ignoreName)
	if err:=os.Rename(path,path+"-original"); err!=nil { t.Fatal(err) }
	if err:=os.Symlink(outside,path); err!=nil { t.Fatal(err) }
	root,err:=os.Open(c.Retained())
	if err!=nil { t.Fatal(err) }
	// Read-only root closure never removes the unexpected symlink or its referent.
	defer func(){ if err:=root.Close(); err!=nil { t.Error(err) } }()
	controls:=pinnedControls{root:root}
	if data,err:=controls.ReadControl(ignoreName); err==nil || len(data)!=0 { t.Fatalf("symlink supplied control bytes: %q %v",data,err) }
	if _,err:=os.Readlink(path); err!=nil { t.Fatal(err) }
	data,err:=os.ReadFile(outside)
	if err!=nil || string(data)!=ownedIgnoreContent { t.Fatalf("outside target changed: %q %v",data,err) }
}

// TestPinnedControlsDetectReplacementAfterDecode keeps control custody through inspection.
//
// Example: an equivalent declaration installed after its read remains a foreign inode.
func TestPinnedControlsDetectReplacementAfterDecode(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	root,err:=os.Open(c.Retained())
	if err!=nil { t.Fatal(err) }
	// The root and saved control pins remain live until validation has completed.
	defer func(){ if err:=root.Close(); err!=nil { t.Error(err) } }()
	controls:=pinnedControls{root:root}
	// Release only held metadata pins, preserving original and replaced files.
	defer func(){ if err:=controls.Close(); err!=nil { t.Error(err) } }()
	data,err:=controls.ReadControl(declarationName)
	if err!=nil { t.Fatal(err) }
	path:=filepath.Join(c.Retained(),declarationName)
	if err:=os.Rename(path,path+"-original"); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(path,data,0400); err!=nil { t.Fatal(err) }
	if err:=controls.Validate(); !errors.Is(err,ErrConflict) { t.Fatalf("late control replacement accepted: %v",err) }
	current,err:=os.ReadFile(path)
	if err!=nil || string(current)!=string(data) { t.Fatalf("foreign equivalent declaration changed: %q %v",current,err) }
}
