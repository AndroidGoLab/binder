package bootstrap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// writeNativeObjectFixture creates real local object bytes, never a mocked reader.
//
// Example: later batch lookup requests an exact OID rather than a revision/path.
func writeNativeObjectFixture(t *testing.T, git string, environment []string, kind string, data []byte) string {
	t.Helper()
	command := exec.Command(git, "hash-object", "-w", "-t", kind, "--stdin")
	command.Env = environment
	command.Stdin = bytes.NewReader(data)
	output, err := command.Output()
	require.NoError(t, err)
	return strings.TrimSuffix(string(output), "\n")
}

// TestNativeGitObjectsFirstEnvironmentAndHeldCWD preserves the native Git context.
//
// Example: the later duplicate object-directory key must not win through exec.Cmd.
func TestNativeGitObjectsFirstEnvironmentAndHeldCWD(t *testing.T) {
	git, environment := nativeGitFixture(t)
	payload := []byte("package fixture\n")
	oid := writeNativeObjectFixture(t, git, environment, "blob", payload)
	cwd, err := os.Getwd()
	require.NoError(t, err)
	environment = append(environment, "GIT_OBJECT_DIRECTORY="+filepath.Join(cwd,".git","objects"), "GIT_OBJECT_DIRECTORY=/not-selected")
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release only this fixture's held native caller resources.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	t.Chdir(t.TempDir())
	objects, err := OpenNativeGitObjects(context.Background(), NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, "sha1")
	require.NoError(t, err)
	registerNativeObjectsFixtureCleanup(t,objects)
	object, err := objects.Read(oid)
	require.NoError(t, err)
	require.Equal(t, "blob", object.Kind)
	require.Equal(t, payload, object.Data)
	require.NoError(t, objects.Close())
	require.NoError(t, objects.Close())
	_, err = objects.Read(oid)
	require.Error(t, err)
}

// TestNativeGitObjectsMissingOIDDoesNotFallback never substitutes live source/HEAD.
//
// Example: a real batch missing-object response returns no payload and fails custody.
func TestNativeGitObjectsMissingOIDDoesNotFallback(t *testing.T) {
	git, environment := nativeGitFixture(t)
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release only the actual captured native caller.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	objects, err := OpenNativeGitObjects(context.Background(), NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, "sha1")
	require.NoError(t, err)
	registerNativeObjectsFixtureCleanup(t,objects)
	object, err := objects.Read(strings.Repeat("0",40))
	require.Error(t, err)
	require.Empty(t, object.Data)
	// EOF exit versus own kill is a real race; expose either actual reap result.
	if closeErr := objects.Close(); closeErr != nil { t.Logf("failed-session reap: %v",closeErr) }
}

// TestNativeGitObjectsCancellationSettlesOwnProcess uses actual cancellation custody.
//
// Example: cancellation must unblock reads/pipes and Close, not merely set a receipt.
func TestNativeGitObjectsCancellationSettlesOwnProcess(t *testing.T) {
	git, environment := nativeGitFixture(t)
	caller, err := CaptureNativeCaller(git, environment)
	require.NoError(t, err)
	// Release this fixture's actual native caller resources.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	ctx, cancel := context.WithCancel(context.Background())
	objects, err := OpenNativeGitObjects(ctx, NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}}, "sha1")
	require.NoError(t, err)
	cancel()
	settled := make(chan error,1)
	go closeNativeObjectsFixture(objects,settled)
	select {
	case err := <-settled: require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5*time.Second): t.Fatal("owned native object process did not settle")
	}
}

// closeNativeObjectsFixture lets the test observe actual Close completion.
//
// Example: no polling or process-name kill stands in for the owned process result.
func closeNativeObjectsFixture(objects *NativeGitObjects, settled chan<- error) { settled <- objects.Close() }

// TestSharedGitObjectVerifierRejectsCorruption checks the sole hash/framing parser.
//
// Example: a correctly framed response with changed bytes is not trusted by OID text.
func TestSharedGitObjectVerifierRejectsCorruption(t *testing.T) {
	oid := "ce013625030ba8dba906f756967f9e9ca394464a"
	_, err := readGitObject(io.Discard, bufio.NewReader(strings.NewReader(oid+" blob 6\nwrong!\n")), "sha1", oid)
	require.ErrorContains(t, err, "hash mismatch")
	_, err = readGitObject(io.Discard, bufio.NewReader(strings.NewReader(oid+" blob 6\nhello\n!")), "sha1", oid)
	require.ErrorContains(t, err, "delimiter")
}

// TestNativeSparseObjectRetainsBytePathsAndStages checks the existing shared walker.
//
// Example: binary tree names survive without text serialization or stage-zero collapse.
func TestNativeSparseObjectRetainsBytePathsAndStages(t *testing.T) {
	git, environment := nativeGitFixture(t)
	blob := writeNativeObjectFixture(t,git,environment,"blob",[]byte("package fixture\n"))
	rawOID, err := hex.DecodeString(blob)
	require.NoError(t,err)
	name := []byte("raw\xff\n.go")
	treeData := append([]byte("100644 "),name...)
	treeData = append(treeData,0)
	treeData = append(treeData,rawOID...)
	tree := writeNativeObjectFixture(t,git,environment,"tree",treeData)
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Hold actual caller context through both exact native tree/blob reads.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	objects, err := OpenNativeGitObjects(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},"sha1")
	require.NoError(t,err)
	// Close the actual single batch used by both parser checks.
	t.Cleanup(func() { require.NoError(t,objects.Close()) })
	original := SemanticEntry{Path:[]byte("hidden/"),Mode:"040000",OID:tree,Stage:2,RawFlags:0x6000,ExtendedFlags:0x4000}
	expansion, err := ExpandIndexEntries([]SemanticEntry{original},objects,"sha1")
	require.NoError(t,err)
	require.Len(t,expansion.Entries,1)
	entry := expansion.Entries[0]
	require.Equal(t,append([]byte("hidden/"),name...),entry.Path)
	require.Equal(t,2,entry.Stage)
	require.Equal(t,original.RawFlags,entry.RawFlags)
	require.Equal(t,original.ExtendedFlags,entry.ExtendedFlags)
	require.Equal(t,blob,entry.OID)
	require.Equal(t,treeData,expansion.Trees[tree])
	original.OID = blob
	_, err = ExpandIndexEntries([]SemanticEntry{original},objects,"sha1")
	require.ErrorContains(t,err,"not a tree")
}

// registerNativeObjectsFixtureCleanup settles the actual batch even on assertion failure.
// Explicit success/invalid-session Close assertions remain in each fixture body.
//
// Example: a failed payload assertion does not abandon an owned Git child.
func registerNativeObjectsFixtureCleanup(t *testing.T, objects *NativeGitObjects) {
	t.Helper()
	// Preserve actual failure status without hiding the primary fixture assertion.
	t.Cleanup(func() { if err := objects.Close(); err != nil { t.Logf("fixture batch reap: %v",err) } })
}
