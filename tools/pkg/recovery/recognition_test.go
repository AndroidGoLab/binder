package recovery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestRecognitionScopeIgnoresTemporaryAbsentClaimRoot prevents false negatives under root ABA.
//
// Example: an empty replacement directory cannot hide the original pinned recovery declaration.
func TestRecognitionScopeIgnoresTemporaryAbsentClaimRoot(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	if err:=c.Close(); err!=nil { t.Fatal(err) }
	dir:=c.Retained()
	scope,err:=openRecognitionScope(dir)
	if err!=nil { t.Fatal(err) }
	// Keep the directory and marker pins until the simulated ABA has completed.
	defer func(){ if err:=scope.Close(); err!=nil { t.Error(err) } }()
	saved:=dir+"-saved"
	if err:=os.Rename(dir,saved); err!=nil { t.Fatal(err) }
	if err:=os.Mkdir(dir,0700); err!=nil { t.Fatal(err) }
	m,decodeErr:=decodeRecoveryManifest(scope.dir,scope)
	if err:=os.Rename(dir,dir+"-ordinary"); err!=nil { t.Fatal(err) }
	if err:=os.Rename(saved,dir); err!=nil { t.Fatal(err) }
	if decodeErr!=nil || m==nil || m.Intent.Producer!="aidl" { t.Fatalf("temporary path hid pinned declaration: %+v %v",m,decodeErr) }
	if err:=scope.Validate(); err!=nil { t.Fatal(err) }
	if ok,err:=Recognize(dir); !ok || err!=nil { t.Fatalf("restored original unrecognized: %v %v",ok,err) }
}

// TestRecognitionScopeIgnoresTemporaryForeignClaim protects ordinary content under root ABA.
//
// Example: a foreign valid claim at a temporary pathname cannot exclude the pinned ordinary root.
func TestRecognitionScopeIgnoresTemporaryForeignClaim(t *testing.T) {
	t.Parallel()
	supported(t)
	parent:=t.TempDir()
	dir:=filepath.Join(parent,".binder-recovery-ordinary")
	if err:=os.Mkdir(dir,0700); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,"user.go"),[]byte("ordinary source"),0600); err!=nil { t.Fatal(err) }
	scope,err:=openRecognitionScope(dir)
	if err!=nil { t.Fatal(err) }
	// The actual ordinary directory remains pinned while its logical pathname is replaced.
	defer func(){ if err:=scope.Close(); err!=nil { t.Error(err) } }()
	saved:=dir+"-saved"
	if err:=os.Rename(dir,saved); err!=nil { t.Fatal(err) }
	if err:=os.Mkdir(dir,0700); err!=nil { t.Fatal(err) }
	publication,err:=Standalone(parent,"test-owned copied foreign descriptor; no mutation authority")
	if err!=nil { t.Fatal(err) }
	data,err:=json.Marshal(manifest{Version:manifestVersion,Directory:filepath.Base(dir),Intent:Declaration{Producer:"foreign",Path:"out.go",Action:Create},Publication:publication.evidence,OriginalParent:[]byte(parent)})
	if err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,declarationName),data,0400); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,ignoreName),[]byte(ownedIgnoreContent),0400); err!=nil { t.Fatal(err) }
	m,decodeErr:=decodeRecoveryManifest(scope.dir,scope)
	if err:=os.Rename(dir,dir+"-foreign"); err!=nil { t.Fatal(err) }
	if err:=os.Rename(saved,dir); err!=nil { t.Fatal(err) }
	if decodeErr!=nil || m!=nil { t.Fatalf("foreign declaration excluded ordinary pinned root: %+v %v",m,decodeErr) }
	if err:=scope.Validate(); err!=nil { t.Fatal(err) }
	data,err=os.ReadFile(filepath.Join(dir,"user.go"))
	if err!=nil || string(data)!="ordinary source" { t.Fatalf("ordinary input changed: %q %v",data,err) }
}

// TestRecognitionUnsupportedPrimitiveIsExplicit preserves claimed roots on unsupported hosts.
//
// Example: a copied declaration never becomes an ordinary false result because nofollow reads are unavailable.
func TestRecognitionUnsupportedPrimitiveIsExplicit(t *testing.T) {
	t.Parallel()
	parent:=t.TempDir()
	dir:=filepath.Join(parent,".binder-recovery-copied")
	if err:=os.Mkdir(dir,0700); err!=nil { t.Fatal(err) }
	publication,err:=Standalone(parent,"copied descriptor fixture only, never live custody")
	if err!=nil { t.Fatal(err) }
	data,err:=json.Marshal(manifest{Version:manifestVersion,Directory:filepath.Base(dir),Intent:Declaration{Producer:"aidl",Path:"out.go",Action:Create},Publication:publication.evidence,OriginalParent:[]byte(parent)})
	if err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,declarationName),data,0400); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(filepath.Join(dir,ignoreName),[]byte(ownedIgnoreContent),0400); err!=nil { t.Fatal(err) }
	ok,err:=Recognize(dir)
	if (runtime.GOOS=="linux" || runtime.GOOS=="android") && (runtime.GOARCH=="arm64" || runtime.GOARCH=="amd64") {
		if !ok || err!=nil { t.Fatalf("supported nofollow reader rejected copied evidence: %v %v",ok,err) }
		return
	}
	if ok || !errors.Is(err,ErrUnsupported) { t.Fatalf("unsupported claim silently classified: %v %v",ok,err) }
	data,err=os.ReadFile(filepath.Join(dir,ignoreName))
	if err!=nil || string(data)!=ownedIgnoreContent { t.Fatalf("unsupported recognition changed evidence: %q %v",data,err) }
}

// TestRecognizeObservedRejectsDifferentWalkerRootBeforeDecode binds classification to copy custody.
//
// Example: a pathname replacement cannot classify its malformed claim for another held directory.
func TestRecognizeObservedRejectsDifferentWalkerRootBeforeDecode(t *testing.T) {
	t.Parallel()
	supported(t)
	parent:=t.TempDir()
	dir:=filepath.Join(parent,".binder-recovery-walker")
	if err:=os.Mkdir(dir,0700); err!=nil { t.Fatal(err) }
	walker,err:=os.Open(dir)
	if err!=nil { t.Fatal(err) }
	// The walker retains its real directory descriptor throughout classification and copy work.
	defer func(){ if err:=walker.Close(); err!=nil { t.Error(err) } }()
	expected,err:=walker.Stat()
	if err!=nil { t.Fatal(err) }
	if err:=os.Rename(dir,dir+"-original"); err!=nil { t.Fatal(err) }
	if err:=os.Mkdir(dir,0700); err!=nil { t.Fatal(err) }
	claim:=filepath.Join(dir,declarationName)
	if err:=os.WriteFile(claim,[]byte("foreign malformed claim"),0600); err!=nil { t.Fatal(err) }
	ok,err:=RecognizeObserved(dir,expected)
	if ok || !errors.Is(err,ErrConflict) { t.Fatalf("different root reached claim decode: %v %v",ok,err) }
	data,err:=os.ReadFile(claim)
	if err!=nil || string(data)!="foreign malformed claim" { t.Fatalf("foreign claim changed: %q %v",data,err) }
}

// TestRecognizeObservedPreservesBothRoleResultsForMatchingPinnedRoots retains one canonical policy.
//
// Example: matched recovery roots are protected while matched ordinary directories remain visible.
func TestRecognizeObservedPreservesBothRoleResultsForMatchingPinnedRoots(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	root,err:=os.Open(c.Retained())
	if err!=nil { t.Fatal(err) }
	// Hold recovery directory custody until all canonical comparisons finish.
	defer func(){ if err:=root.Close(); err!=nil { t.Error(err) } }()
	expected,err:=root.Stat()
	if err!=nil { t.Fatal(err) }
	if ok,err:=RecognizeObserved(c.Retained(),expected); !ok || err!=nil { t.Fatalf("matched recovery role lost: %v %v",ok,err) }
	ordinary:=t.TempDir()
	ordinaryRoot,err:=os.Open(ordinary)
	if err!=nil { t.Fatal(err) }
	// Ordinary content also stays pinned rather than being classified through a substitute path.
	defer func(){ if err:=ordinaryRoot.Close(); err!=nil { t.Error(err) } }()
	ordinaryInfo,err:=ordinaryRoot.Stat()
	if err!=nil { t.Fatal(err) }
	if ok,err:=RecognizeObserved(ordinary,ordinaryInfo); ok || err!=nil { t.Fatalf("ordinary matched root excluded: %v %v",ok,err) }
	if ok,err:=RecognizeObserved(ordinary,nil); ok || !errors.Is(err,ErrConflict) { t.Fatalf("missing walker identity became unbound recognition: %v %v",ok,err) }
	fileInfo,err:=os.Stat(filepath.Join(c.Retained(),declarationName))
	if err!=nil { t.Fatal(err) }
	if ok,err:=RecognizeObserved(c.Retained(),fileInfo); ok || !errors.Is(err,ErrConflict) { t.Fatalf("file metadata accepted as directory custody: %v %v",ok,err) }
}
