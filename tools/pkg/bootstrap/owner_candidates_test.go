package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestOwnerSelectionWirePreservesRawBytes checks the actual NUL protocol grammar.
//
// Example: newline/non-UTF8 paths are bytes, never lines, shell words or Unicode text.
func TestOwnerSelectionWirePreservesRawBytes(t *testing.T) {
	first := string([]byte("raw\xff\n.go"))
	selected, err := parseOwnerSelection(append(append([]byte(first),0),[]byte("other.go\x00")...))
	require.NoError(t,err)
	require.Len(t,selected,2)
	_, exists := selected[first]
	require.True(t,exists)
	_, err = parseOwnerSelection([]byte("missing-terminator.go"))
	require.Error(t,err)
	_, err = parseOwnerSelection([]byte("\x00"))
	require.Error(t,err)
	_, err = parseOwnerSelection([]byte("same.go\x00same.go\x00"))
	require.Error(t,err)
	selected, err = parseOwnerSelection(nil)
	require.NoError(t,err)
	require.Empty(t,selected)
}

// TestWriteOwnerCandidatesRetainsEveryStageModeAndRawPath checks canonical records.
//
// Example: symlink/gitlink metadata is retained, not relabeled as Go blob ownership.
func TestWriteOwnerCandidatesRetainsEveryStageModeAndRawPath(t *testing.T) {
	handoff := modeFixtureRoot(t)
	entries := []SemanticEntry{
		{Path:[]byte("raw\xff\n.go"),Mode:"100644",OID:"regular",Stage:1,RawFlags:0x5000,ExtendedFlags:0x2000},
		{Path:[]byte("raw\xff\n.go"),Mode:"120000",OID:"symlink",Stage:2},
		{Path:[]byte("submodule"),Mode:"160000",OID:"gitlink",Stage:0},
	}
	record, err := writeOwnerCandidates(handoff,entries)
	require.NoError(t,err)
	data, err := os.ReadFile(filepath.Join(handoff.Name(),string(record.Path)))
	require.NoError(t,err)
	var decoded []SemanticEntry
	require.NoError(t,json.Unmarshal(data,&decoded))
	require.Equal(t,entries,decoded)
	require.Equal(t,int64(len(data)),record.Size)
	_, err = writeOwnerCandidates(handoff,entries)
	require.Error(t,err)
	preserved, err := os.ReadFile(filepath.Join(handoff.Name(),string(record.Path)))
	require.NoError(t,err)
	require.True(t,bytes.Equal(data,preserved))
}

// TestCaptureRegularOwnerStagesAndDeduplicate uses verified REAL native blob objects.
//
// Example: matching regular stages are captured; symlink/gitlink entries stay metadata.
func TestCaptureRegularOwnerStagesAndDeduplicate(t *testing.T) {
	git, environment := nativeGitFixture(t)
	one := writeNativeObjectFixture(t,git,environment,"blob",[]byte("package one\n"))
	two := writeNativeObjectFixture(t,git,environment,"blob",[]byte("package two\n"))
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Retain actual native caller until its batch is settled.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	objects, err := OpenNativeGitObjects(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},"sha1")
	require.NoError(t,err)
	registerNativeObjectsFixtureCleanup(t,objects)
	entries := []SemanticEntry{
		{Path:[]byte("owner.go"),Mode:"100644",OID:one,Stage:1},
		{Path:[]byte("owner.go"),Mode:"100755",OID:two,Stage:2,ExtendedFlags:0x2000},
		{Path:[]byte("owner.go"),Mode:"120000",OID:"must-not-read-symlink",Stage:3},
		{Path:[]byte("owner.go"),Mode:"160000",OID:"must-not-read-commit",Stage:0},
		{Path:[]byte("other.go"),Mode:"100644",OID:one,Stage:0},
	}
	before := append([]SemanticEntry(nil),entries...)
	handoff := modeFixtureRoot(t)
	blobs, err := CaptureOwnerBlobs(entries,map[string]struct{}{"owner.go":{},"other.go":{}},objects,handoff.Name())
	require.NoError(t,err)
	require.Len(t,blobs,2)
	require.Equal(t,before,entries)
	for _, blob := range blobs {
		data, err := os.ReadFile(filepath.Join(handoff.Name(),string(blob.Content.Path)))
		require.NoError(t,err)
		require.True(t,bytes.Equal(data,[]byte("package one\n")) || bytes.Equal(data,[]byte("package two\n")))
	}
	require.NoError(t,objects.Close())
}

// TestCaptureOwnerRequiresRegularMatch rejects invented selection or non-owner modes.
//
// Example: retaining a gitlink does not authorize reading its commit as Go source.
func TestCaptureOwnerRequiresRegularMatch(t *testing.T) {
	for _, entries := range [][]SemanticEntry{
		{{Path:[]byte("owner.go"),Mode:"120000",OID:"not-go"}},
		{{Path:[]byte("owner.go"),Mode:"160000",OID:"not-go"}},
		nil,
	} {
		_, err := CaptureOwnerBlobs(entries,map[string]struct{}{"owner.go":{}},nil,modeFixtureRoot(t).Name())
		require.Error(t,err)
	}
}

// TestCaptureOwnerRejectsTreeAndMissingObject uses actual Git object verification.
//
// Example: a regular-mode record cannot elevate tree or unavailable bytes to Go blob.
func TestCaptureOwnerRejectsTreeAndMissingObject(t *testing.T) {
	git, environment := nativeGitFixture(t)
	tree := writeNativeObjectFixture(t,git,environment,"tree",nil)
	caller, err := CaptureNativeCaller(git,environment)
	require.NoError(t,err)
	// Retain actual caller through both valid-kind and failed-read checks.
	t.Cleanup(func() { require.NoError(t,caller.Close()) })
	objects, err := OpenNativeGitObjects(context.Background(),NativeGoCommand{Caller:caller,Argv0:"git",Files:[]*os.File{os.Stdin,os.Stdout,os.Stderr}},"sha1")
	require.NoError(t,err)
	registerNativeObjectsFixtureCleanup(t,objects)
	required := map[string]struct{}{"owner.go":{}}
	_, err = CaptureOwnerBlobs([]SemanticEntry{{Path:[]byte("owner.go"),Mode:"100644",OID:tree}},required,objects,modeFixtureRoot(t).Name())
	require.ErrorContains(t,err,"not a blob")
	_, err = CaptureOwnerBlobs([]SemanticEntry{{Path:[]byte("owner.go"),Mode:"100644",OID:"0000000000000000000000000000000000000000"}},required,objects,modeFixtureRoot(t).Name())
	require.Error(t,err)
}
