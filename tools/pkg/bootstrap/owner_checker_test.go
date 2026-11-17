package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// buildActualOwnerCheckerFixture builds REAL composed canonical C, never a helper.
// This is UNRUN test SOURCE; its project compile/cache/network effects need Main's
// authorization after full composition, and cannot qualify the bootstrap entry gate.
//
// Example: missing frozen C integration is a test failure, not a skip/fake checker.
func buildActualOwnerCheckerFixture(t *testing.T) string {
	t.Helper()
	repository, err := filepath.Abs(filepath.Join("..","..",".."))
	require.NoError(t,err)
	_, err = os.Stat(filepath.Join(repository,"go.mod"))
	require.NoError(t,err)
	compiler, err := exec.LookPath("go")
	require.NoError(t,err)
	checker := filepath.Join(t.TempDir(),"check-generated")
	command := exec.Command(compiler,"build","-o",checker,"./tools/cmd/check-generated")
	command.Dir = repository
	output, err := command.CombinedOutput()
	require.NoError(t,err,string(output))
	return checker
}

// TestCaptureParentOwnersActualCanonicalChecker joins the REAL selector and objects.
//
// Example: native aliases are excluded solely by C, mixed modes/stages stay metadata.
func TestCaptureParentOwnersActualCanonicalChecker(t *testing.T) {
	checker := buildActualOwnerCheckerFixture(t)
	git, environment := nativeGitFixture(t)
	one := writeNativeObjectFixture(t,git,environment,"blob",[]byte("package one\n"))
	two := writeNativeObjectFixture(t,git,environment,"blob",[]byte("package two\n"))
	link := writeNativeObjectFixture(t,git,environment,"blob",[]byte("native_impls/ignored.go"))
	name := []byte("owner\xff\n.go")
	entries := []SemanticEntry{
		{Path:name,Mode:"100644",OID:one,Stage:1},
		{Path:name,Mode:"100755",OID:two,Stage:2},
		{Path:name,Mode:"120000",OID:link,Stage:3},
		{Path:[]byte("other.go"),Mode:"100644",OID:one,Stage:0},
		{Path:[]byte("native_impls/ignored.go"),Mode:"100644",OID:one,Stage:0},
	}
	var indexInput bytes.Buffer
	for _, entry := range entries {
		_, err := fmt.Fprintf(&indexInput,"%s %s %d\t",entry.Mode,entry.OID,entry.Stage)
		require.NoError(t,err)
		_, err = indexInput.Write(entry.Path)
		require.NoError(t,err)
		require.NoError(t,indexInput.WriteByte(0))
	}
	index := exec.Command(git,"update-index","-z","--index-info")
	index.Env = environment
	index.Stdin = &indexInput
	output, err := index.CombinedOutput()
	require.NoError(t,err,string(output))
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Retain actual original Git caller until its borrowed consumers close.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	checkerCaller, err := CaptureNativeCaller(checker,environment)
	require.NoError(t,err)
	// This is the actual freshly compiled canonical C executable/cwd, not a mock.
	t.Cleanup(func() { require.NoError(t,checkerCaller.Close()) })
	handoff := modeFixtureRoot(t)
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},handoff)
	require.NoError(t,err)
	// Parent owns the original cooperating lease, not the owner records.
	t.Cleanup(func() { require.NoError(t,parent.Close()) })
	live, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Settle actual batch on any assertion failure; root/caller remain borrowed.
	t.Cleanup(func() { if err := live.Close(); err != nil { t.Logf("owner fixture batch reap: %v",err) } })
	capture, err := CaptureParentOwners(context.Background(),live,NativeGoCommand{Caller:checkerCaller,Argv0:checker,Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}})
	require.NoError(t,err)
	require.Equal(t,live.Entries(),capture.Metadata)
	require.Len(t,capture.Metadata,5)
	require.Len(t,capture.Selected,2)
	_, selected := capture.Selected[string(name)]
	require.True(t,selected)
	_, selected = capture.Selected["native_impls/ignored.go"]
	require.False(t,selected)
	require.Len(t,capture.Blobs,2)
	for _, blob := range capture.Blobs {
		require.NotEqual(t,link,blob.OID)
		data, err := os.ReadFile(filepath.Join(handoff.Name(),string(blob.Content.Path)))
		require.NoError(t,err)
		sum := sha256.Sum256(data)
		require.Equal(t,hex.EncodeToString(sum[:]),blob.Content.SHA256)
		require.Equal(t,int64(len(data)),blob.Content.Size)
	}
	data, err := os.ReadFile(filepath.Join(handoff.Name(),string(capture.Candidates.Path)))
	require.NoError(t,err)
	var candidates []SemanticEntry
	require.NoError(t,json.Unmarshal(data,&candidates))
	require.Equal(t,capture.Metadata,candidates)
	// This proves only collection semantics when run, NOT conflict/ITA verification acceptance.
	require.NoError(t,live.Validate())
	require.NoError(t,live.Close())
	// REAL C validates ALL records before accepting any NUL path; an ordinary
	// valid first entry cannot leak partial accepted output before a bad last one.
	badHandoff := modeFixtureRoot(t)
	_, err = writeOwnerCandidates(badHandoff,[]SemanticEntry{
		{Path:[]byte("would-select.go"),Mode:"100644",OID:one},
		{Path:[]byte("unexpanded"),Mode:"040000",OID:one},
	})
	require.NoError(t,err)
	rejected, err := (NativeGoCommand{Caller:checkerCaller,Argv0:checker,Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}).Output(context.Background(),"-internal-select-owners","-handoff",badHandoff.Name())
	require.Error(t,err)
	require.Empty(t,rejected)
}

// TestCaptureParentOwnersLeaseFailureBeforeCandidateWrite needs no invented receipt.
//
// Example: closed actual parent prevents selector launch or any candidate publication.
func TestCaptureParentOwnersLeaseFailureBeforeCandidateWrite(t *testing.T) {
	git, environment := nativeGitFixture(t)
	require.NoError(t,os.WriteFile(filepath.Join(".git","index"),indexFixture(0,0),0600))
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Retain the actual native caller through failed owner preflight.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	handoff := modeFixtureRoot(t)
	parent, err := CaptureParentIndex(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},handoff)
	require.NoError(t,err)
	live, err := CaptureParentSparse(context.Background(),parent)
	require.NoError(t,err)
	// Close actual batch even if a later fixture assertion fails.
	t.Cleanup(func() { if err := live.Close(); err != nil { t.Logf("closed-parent batch reap: %v",err) } })
	require.NoError(t,parent.Close())
	capture, err := CaptureParentOwners(context.Background(),live,NativeGoCommand{})
	require.Error(t,err)
	require.Empty(t,capture.Metadata)
	_, err = os.Stat(filepath.Join(handoff.Name(),"owner-candidates.json"))
	require.True(t,os.IsNotExist(err))
	require.NoError(t,live.Close())
}
