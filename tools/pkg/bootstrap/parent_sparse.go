package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
)

// ParentObjectCapture owns one native object batch and its expanded frozen view.
// Parent selected-index lease, caller and private handoff stay borrowed and live.
// Data accessors return immutable borrowed slice data, never clean/owner authority.
//
// Example: dependent owner capture reuses this session and all-stage Entries.
type ParentObjectCapture struct {
	parent *ParentIndexCapture
	objects *NativeGitObjects
	entries []SemanticEntry
	trees []CapturedFile
	closed bool
}

// CaptureParentSparse expands ONLY the parent's already split-merged raw entries.
// It persists exact supporting tree payloads without another index extraction,
// source-file fallback, HEAD query or selected-index refresh. The object session
// remains live for dependent owner capture; callers must Close it before parent.
//
// Example: hidden sparse members remain available even absent from original disk.
func CaptureParentSparse(
	ctx context.Context,
	parent *ParentIndexCapture,
) (_ *ParentObjectCapture, result error) {
	if parent == nil { return nil, errors.New("sparse capture requires actual parent lease") }
	if err := parent.Validate(); err != nil { return nil, err }
	if err := validateParentExtensions(parent.frozen.View); err != nil { return nil, err }
	if parent.frozen.SharedView != nil {
		if err := validateParentExtensions(*parent.frozen.SharedView); err != nil { return nil, err }
	}
	objects, err := OpenNativeGitObjects(ctx,parent.command,parent.git.ObjectFormat)
	if err != nil { return nil, err }
	capture := &ParentObjectCapture{parent:parent,objects:objects}
	defer closeFailedParentObjects(capture,&result)
	output, err := parent.handoff.Open(".")
	if err != nil { return nil, err }
	defer closeNativeIndexDirectory(output,&result)
	outputPath := fmt.Sprintf("/proc/self/fd/%d",output.Fd())
	identity, err := os.Stat(outputPath)
	if err != nil { return nil, err }
	if !os.SameFile(parent.handoffIdentity,identity) { return nil, errors.New("sparse output differs from actual held handoff") }
	capture.entries, capture.trees, err = ExpandSparseEntries(parent.frozen.Entries,capture,outputPath,parent.git.ObjectFormat)
	if err != nil { return nil, err }
	if err := capture.Validate(); err != nil { return nil, err }
	return capture, nil
}

// validateParentExtensions rejects uninterpreted mandatory semantic extensions.
// RawIndex already parsed link and the actual shared generation was merged once;
// sdir's current empty marker permits existing sparse tree expansion. Optional
// uppercase extensions do not redefine membership. Unknown semantics never vanish.
//
// Example: raw bytes/digest alone cannot justify ignoring a new lowercase extension.
func validateParentExtensions(view RawIndex) error {
	for name, payload := range view.Extensions {
		if len(name) == 4 && name[0] >= 'A' && name[0] <= 'Z' { continue }
		switch name {
		case "link":
		case "sdir":
			if len(payload) != 0 { return errors.New("unsupported sparse-index marker payload") }
		default: return fmt.Errorf("unsupported mandatory index extension %q",name)
		}
	}
	return nil
}

// Read validates the SAME actual parent lease before AND after exact object read.
// It supplies ObjectSource for the existing single sparse parser and later blobs.
// No capability is obtained from returned kind/hash data; original object/config
// custody and wrapper/helper/family effects remain the runtime owner's contract.
//
// Example: releasing the parent lease stops further reads through this wrapper.
func (c *ParentObjectCapture) Read(oid string) (GitObject,error) {
	if err := c.Validate(); err != nil { return GitObject{},err }
	object, err := c.objects.Read(oid)
	if err != nil { return GitObject{},err }
	if err := c.Validate(); err != nil { return GitObject{},err }
	return object,nil
}

// Validate requires the retained REAL parent lease, not a manifest receipt.
//
// Example: a closed object session cannot be handed to the owner selector phase.
func (c *ParentObjectCapture) Validate() error {
	if c.closed { return errors.New("parent object capture is closed") }
	return c.parent.Validate()
}

// Entries returns immutable sparse-expanded membership from this ONE generation.
// Original flags/stage and every entry remain; this is not a selected-owner set.
//
// Example: stage-zero collapse or native/YAML ownership is not inferred here.
func (c *ParentObjectCapture) Entries() []SemanticEntry { return c.entries }

// Trees returns immutable file descriptors of the supporting exact tree payloads.
//
// Example: these handoff-relative paths bind bytes, not original mutation authority.
func (c *ParentObjectCapture) Trees() []CapturedFile { return c.trees }

// Close releases ONLY the owned native object session; parent custody stays live.
// No root, audit, partial object payload, original bytes or retained recovery is removed.
//
// Example: later runtime owner separately closes parent before fresh original clean.
func (c *ParentObjectCapture) Close() error {
	if c.closed { return nil }
	c.closed = true
	return c.objects.Close()
}

// closeFailedParentObjects settles the started object session after any failure.
//
// Example: partial private tree evidence survives errors without a fake cleanup mode.
func closeFailedParentObjects(capture *ParentObjectCapture,result *error) {
	if *result != nil { *result = errors.Join(*result,capture.Close()) }
}
