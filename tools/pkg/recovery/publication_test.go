package recovery

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// standaloneTest supplies explicit caller-owned fixture context, not inferred Git absence.
//
// Example: unit tests model an isolated temporary output tree with no external index caller.
func standaloneTest(
	t *testing.T,
	root string,
) *PublicationScope {
	t.Helper()
	scope, err := Standalone(root, "test owns this temporary standalone output tree and selects no Git worktree/index")
	if err != nil { t.Fatal(err) }
	return scope
}

// gitFixture runs Git only inside a test-owned repository with isolated configuration.
//
// Example: CI behavior tests exercise actual add -A rather than matching source text.
func gitFixture(
	t *testing.T,
	root string,
	args ...string,
) []byte {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath="+os.DevNull}, args...)...)
	cmd.Dir = root
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") { cmd.Env = append(cmd.Env, entry) }
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	output, err := cmd.CombinedOutput()
	if err != nil { t.Fatalf("git %v: %v\n%s", args, err, output) }
	return output
}

// TestPublicationContextCannotBeInferred rejects a missing publication boundary.
//
// Example: missing caller evidence never silently becomes a standalone producer.
func TestPublicationContextCannotBeInferred(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if _, err := Declare(root, Declaration{Producer:"aidl", Path:"out.go", Action:Create}, nil); err == nil { t.Fatal("missing context accepted") }
	if _, err := Standalone(root, ""); err == nil { t.Fatal("missing absence evidence accepted") }
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 { t.Fatalf("missing authority mutated output: %v %v", entries, err) }
}

// TestGitCILeavesCustodyUnstagedAndUserChangesVisible exercises the actual CI command pair.
//
// Example: retained old bytes remain ignored while output additions, deletions, and lookalikes stage.
func TestGitCILeavesCustodyUnstagedAndUserChangesVisible(t *testing.T) {
	t.Parallel()
	supported(t)
	root := t.TempDir()
	gitFixture(t, root, "init", "--quiet")
	old := []byte("owned generated output")
	if err := os.WriteFile(filepath.Join(root, "out.go"), old, 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(root, "deleted.go"), []byte("obsolete"), 0600); err != nil { t.Fatal(err) }
	gitFixture(t, root, "add", "-A")
	baseline := strings.TrimSpace(string(gitFixture(t, root, "write-tree")))
	tracked := gitFixture(t, root, "ls-files", "-z")
	index, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil { t.Fatal(err) }
	scope, err := SelectedIndex(root, tracked, sha256.Sum256(index), "test exclusively owns repository and index; no other index writers")
	if err != nil { t.Fatal(err) }
	digest := sha256.Sum256(old)
	c, err := Declare(root, Declaration{Producer:"aidl", Path:"out.go", Action:Replace, Preimage:&digest}, scope)
	if err != nil { t.Fatal(err) }
	// Cleanup releases only test-owned descriptors; retained files remain until TempDir cleanup.
	t.Cleanup(func() { if err := c.Close(); err != nil { t.Error(err) } })
	captured, err := c.Capture()
	if err != nil { t.Fatal(err) }
	if _, err := captured.ReadRegular(); err != nil { t.Fatal(err) }
	if err := captured.Validate("aidl"); err != nil { t.Fatal(err) }
	if err := c.Stage([]byte("new output"), 0600); err != nil { t.Fatal(err) }
	if err := c.PublishNoReplace(); err != nil { t.Fatal(err) }
	if err := os.Remove(filepath.Join(root, "deleted.go")); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(root, "added.go"), []byte("new"), 0600); err != nil { t.Fatal(err) }
	lookalike := filepath.Join(root, ".binder-recovery-user")
	if err := os.Mkdir(lookalike, 0700); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(lookalike, "notes"), []byte("ordinary"), 0600); err != nil { t.Fatal(err) }
	untracked := gitFixture(t, root, "ls-files", "--others", "--exclude-standard", "-z")
	if bytes.Contains(untracked, []byte(filepath.Base(c.Retained())+"/")) { t.Fatalf("CI exposes retained data: %q", untracked) }
	if !bytes.Contains(untracked, []byte("added.go\x00")) || !bytes.Contains(untracked, []byte(".binder-recovery-user/notes\x00")) { t.Fatalf("CI hides ordinary inputs: %q", untracked) }
	gitFixture(t, root, "add", "-A")
	staged := gitFixture(t, root, "ls-files", "-z")
	if bytes.Contains(staged, []byte(filepath.Base(c.Retained())+"/")) { t.Fatalf("CI stages retained data: %q", staged) }
	changes := gitFixture(t, root, "diff", "--cached", "--name-status", baseline)
	for _, expected := range []string{"A\tadded.go", "D\tdeleted.go", "M\tout.go", "A\t.binder-recovery-user/notes"} {
		if !bytes.Contains(changes, []byte(expected)) { t.Fatalf("missing %q in staged changes: %s", expected, changes) }
	}
	if ok, err := Recognize(c.Retained()); !ok || err != nil { t.Fatalf("ignored custody unrecognizable: %v %v", ok, err) }
	if ok, err := Recognize(lookalike); ok || err != nil { t.Fatalf("ordinary lookalike excluded: %v %v", ok, err) }
}

// TestTrackedDeletedPrefixIsReallocated excludes tracked paths absent from the filesystem.
// This test changes the process random reader and therefore must not run in parallel.
//
// Example: an index-only path under the first candidate cannot be hidden by a new ignore.
func TestTrackedDeletedPrefixIsReallocated(t *testing.T) {
	supported(t)
	root := t.TempDir()
	first := ".binder-recovery-"+strings.Repeat("00",16)
	second := ".binder-recovery-"+strings.Repeat("01",16)
	gitFixture(t,root,"init","--quiet")
	if err:=os.Mkdir(filepath.Join(root,first),0700); err!=nil { t.Fatal(err) }
	trackedPath:=filepath.Join(root,first,"tracked-deleted.go")
	if err:=os.WriteFile(trackedPath,[]byte("indexed peer"),0600); err!=nil { t.Fatal(err) }
	gitFixture(t,root,"add","-A")
	if err:=os.Remove(trackedPath); err!=nil { t.Fatal(err) }
	if err:=os.Remove(filepath.Join(root,first)); err!=nil { t.Fatal(err) }
	inventory:=gitFixture(t,root,"ls-files","-z")
	index,err:=os.ReadFile(filepath.Join(root,".git","index"))
	if err!=nil { t.Fatal(err) }
	scope, err := SelectedIndex(root, inventory, sha256.Sum256(index), "test exclusively owns actual selected index during allocation and ignore installation")
	if err != nil { t.Fatal(err) }
	original := rand.Reader
	rand.Reader = bytes.NewReader(append(make([]byte,16), bytes.Repeat([]byte{1},16)...))
	// Restore global entropy immediately after the bounded declaration attempt.
	defer func() { rand.Reader = original }()
	c, err := Declare(root, Declaration{Producer:"aidl", Path:"out.go", Action:Create}, scope)
	if err != nil { t.Fatal(err) }
	// Close retains the successful second slot and never mutates the tracked first prefix.
	defer func() { if err := c.Close(); err != nil { t.Error(err) } }()
	if filepath.Base(c.Retained()) != second { t.Fatalf("tracked candidate reused: %s", c.Retained()) }
	if _, err := os.Lstat(filepath.Join(root, first)); !errors.Is(err, os.ErrNotExist) { t.Fatalf("tracked prefix touched: %v", err) }
	if !bytes.Contains(gitFixture(t,root,"ls-files","-z"),[]byte(first+"/tracked-deleted.go\x00")) { t.Fatal("allocation unstaged tracked-deleted data") }
}

// TestModifiedOwnedIgnorePreservesEvidenceAndStopsMutation rejects weakened publication controls.
//
// Example: removing the local ignore cannot grant new capture or publication authority.
func TestModifiedOwnedIgnorePreservesEvidenceAndStopsMutation(t *testing.T) {
	t.Parallel()
	supported(t)
	root := t.TempDir()
	c := declareTest(t,root,nil)
	ignore := filepath.Join(c.Retained(), ".gitignore")
	if err := os.Chmod(ignore,0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(ignore,[]byte("changed"),0600); err != nil { t.Fatal(err) }
	if ok, err := Recognize(c.Retained()); ok || err == nil { t.Fatalf("changed ignore accepted: %v %v",ok,err) }
	if err := c.Stage([]byte("new"),0600); err == nil { t.Fatal("changed ignore allowed mutation") }
	data, err := os.ReadFile(ignore)
	if err != nil || string(data)!="changed" { t.Fatalf("unknown changed ignore overwritten: %q %v",data,err) }
	if _, err := os.Stat(filepath.Join(c.Retained(),"staged")); !errors.Is(err,os.ErrNotExist) { t.Fatalf("staging occurred after guard failure: %v",err) }
}

// TestRawIndexPathsAreNotUnicodeNormalized preserves byte-exact prefix semantics.
//
// Example: invalid UTF-8 in a tracked pathname is not converted into a different name.
func TestRawIndexPathsAreNotUnicodeNormalized(t *testing.T) {
	t.Parallel()
	root:=t.TempDir()
	prefix:=".binder-recovery-raw"
	scope,err:=SelectedIndex(root,[]byte(prefix+"/\xff.go\x00"),sha256.Sum256([]byte("index")),"isolated frozen index")
	if err!=nil { t.Fatal(err) }
	allowed,err:=scope.allows(root,prefix)
	if err!=nil || allowed { t.Fatalf("raw-byte tracked prefix allowed: %v %v",allowed,err) }
	allowed,err=scope.allows(root,prefix+"-peer")
	if err!=nil || !allowed { t.Fatalf("sibling wrongly excluded: %v %v",allowed,err) }
}

// TestMissingOwnedIgnoreCannotBecomeOrdinaryContent preserves an incomplete claim.
//
// Example: removing publication protection makes recognition fail, not descend or erase evidence.
func TestMissingOwnedIgnoreCannotBecomeOrdinaryContent(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	if err:=c.Stage([]byte("keep"),0600); err!=nil { t.Fatal(err) }
	if err:=os.Remove(filepath.Join(c.Retained(),ignoreName)); err!=nil { t.Fatal(err) }
	if ok,err:=Recognize(c.Retained()); ok || err==nil { t.Fatalf("missing owned ignore accepted: %v %v",ok,err) }
	if err:=c.PublishNoReplace(); err==nil { t.Fatal("missing ignore allowed publication") }
	data,err:=os.ReadFile(filepath.Join(c.Retained(),"staged"))
	if err!=nil || string(data)!="keep" { t.Fatalf("evidence lost: %q %v",data,err) }
}

// TestReplacedJournalCannotRedirectCrashEvidence preserves both owned and foreign entries.
//
// Example: replacing the journal pathname cannot make capture write into an unrelated log.
func TestReplacedJournalCannotRedirectCrashEvidence(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	path:=filepath.Join(c.Retained(),"journal")
	if err:=os.Rename(path,filepath.Join(c.Retained(),"retained-journal")); err!=nil { t.Fatal(err) }
	if err:=os.WriteFile(path,[]byte("foreign"),0600); err!=nil { t.Fatal(err) }
	if err:=c.Stage([]byte("new"),0600); !errors.Is(err,ErrConflict) { t.Fatalf("replaced journal accepted: %v",err) }
	data,err:=os.ReadFile(path)
	if err!=nil || string(data)!="foreign" { t.Fatalf("foreign log changed: %q %v",data,err) }
	if _,err:=os.Stat(filepath.Join(c.Retained(),"retained-journal")); err!=nil { t.Fatal(err) }
}

// TestApprovalCannotCrossParentOrSelectedIndex binds legacy consent to its real namespace.
//
// Example: equal bytes and basename cannot reuse another parent's or index's approval.
func TestApprovalCannotCrossParentOrSelectedIndex(t *testing.T) {
	t.Parallel()
	root:=t.TempDir()
	digest:=sha256.Sum256([]byte("legacy"))
	indexA:=sha256.Sum256([]byte("index A"))
	indexB:=sha256.Sum256([]byte("index B"))
	scope,err:=SelectedIndex(root,nil,indexB,"test owns actual selected index boundary")
	if err!=nil { t.Fatal(err) }
	approval:=&OwnerApproval{Owner:"actual owner",Parent:root,Producer:"native",Path:"out.go",Action:Replace,Preimage:digest,Index:IndexEvidence{Kind:ExactIndex,Digest:indexA}}
	d:=Declaration{Producer:"native",Path:"out.go",Action:Replace,Preimage:&digest,Approval:approval}
	if _,err:=Declare(root,d,scope); !errors.Is(err,ErrOwner) { t.Fatalf("foreign index approval accepted: %v",err) }
	approval.Index=IndexEvidence{Kind:NoSelectedIndex}
	approval.Parent=filepath.Join(root,"other")
	if _,err:=Declare(root,d,standaloneTest(t,root)); !errors.Is(err,ErrOwner) { t.Fatalf("foreign parent approval accepted: %v",err) }
	entries,err:=os.ReadDir(root)
	if err!=nil || len(entries)!=0 { t.Fatalf("invalid consent mutated root: %v %v",entries,err) }
}
