package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
)

// SubmoduleNode retains ACTUAL child source/caller/index/object custody and records.
// Record is descriptive C topology, NOT a published complete child v3 manifest.
// Objects stays live through owner capture/consumer handoff; the forest owns Close.
// No checkout at GitlinkOID is performed: dirty current child index remains distinct.
//
// Example: nested current child Go owners are not guessed from the parent's commit.
type SubmoduleNode struct {
	Record SubmoduleCapture
	Index *ParentIndexCapture
	Objects *ParentObjectCapture
	Owners ParentOwnerCapture
	Children []*SubmoduleNode
	source *os.Root
	handoff *os.Root
	caller *NativeCaller
	closed bool
}

// SubmoduleForest owns children only, borrowing the parent's live objects/source.
// It is NOT a global worktree epoch or final v3 handoff. All original/private handles
// stay live until caller explicitly settles this forest before parent/root custody.
//
// Example: retained per-child leases are real resources, not passed manifest claims.
type SubmoduleForest struct {
	Children []*SubmoduleNode
	parent *ParentObjectCapture
	source *os.Root
	local map[string]struct{}
	closed bool
}

// CaptureSubmoduleForest recursively captures initialized current child indexes,
// sparse trees and canonical owner blobs using /3a–c exactly once per child.
// Source must be the ACTUAL held original worktree root, not caller's nested cwd or
// a metadata-only alias. Working bytes remain in the SAME shared full snapshot;
// this leaf does not recopy them or fabricate per-child snapshot/v3 descriptors.
//
// Example: child native environment is explicitly prepared, not blindly inherited.
func CaptureSubmoduleForest(
	ctx context.Context,
	parent *ParentObjectCapture,
	source *os.Root,
	checker NativeGoCommand,
) (_ *SubmoduleForest,result error) {
	if err := ctx.Err(); err != nil { return nil,err }
	if parent == nil || source == nil { return nil,errors.New("submodule forest requires actual parent and original source custody") }
	if err := parent.Validate(); err != nil { return nil,err }
	identity, err := source.Stat(".")
	if err != nil { return nil,err }
	named, err := os.Stat(string(parent.parent.git.WorkTreeRoot))
	if err != nil { return nil,err }
	if !os.SameFile(identity,named) { return nil,errors.New("submodule forest source differs from captured original worktree root") }
	forest := &SubmoduleForest{parent:parent,source:source}
	defer closeFailedSubmoduleForest(forest,&result)
	if err := forest.captureChildren(ctx,parent,source,checker,[]fs.FileInfo{identity},&forest.Children); err != nil { return nil,err }
	if err := forest.Validate(); err != nil { return nil,err }
	return forest,nil
}

// captureChildren follows ONLY frozen expanded gitlinks, with no HEAD/index refresh.
// Each node is recorded before its first owned resource so failure cleanup cannot
// lose an acquired lease/root/session. Duplicate/conflicting gitlinks error instead
// of collapsing stages; current C separately rejects nonzero-stage/ITA semantics.
//
// Example: uninitialized or cyclic source cannot become an empty successful subtree.
func (f *SubmoduleForest) captureChildren(
	ctx context.Context,
	parent *ParentObjectCapture,
	source *os.Root,
	checker NativeGoCommand,
	ancestors []fs.FileInfo,
	children *[]*SubmoduleNode,
) error {
	if err := parent.Validate(); err != nil { return err }
	entries := parent.Entries()
	var gitlinks []int
	var seen map[string]struct{}
	for index := range entries {
		entry := &entries[index]
		if entry.Mode != "160000" { continue }
		name := string(entry.Path)
		if entry.Stage != 0 { return fmt.Errorf("unmerged submodule gitlink stage %d at %q is not representable by current C",entry.Stage,name) }
		if seen == nil { seen = make(map[string]struct{}) }
		if _, duplicate := seen[name]; duplicate { return fmt.Errorf("duplicate frozen submodule path %q",name) }
		seen[name] = struct{}{}
		gitlinks = append(gitlinks,index)
	}
	if len(gitlinks) == 0 { return nil }
	if f.local == nil {
		data, err := f.parent.parent.command.Output(ctx,"rev-parse","--local-env-vars")
		if err != nil { return err }
		f.local, err = parseLocalRepositoryEnvironment(data)
		if err != nil { return err }
	}
	if err := parent.parent.handoff.Mkdir("submodules",0700); err != nil { return err }
	for _, index := range gitlinks {
		entry := &entries[index]
		if err := ctx.Err(); err != nil { return err }
		if err := parent.Validate(); err != nil { return err }
		name := string(entry.Path)
		relative := "submodules/"+strconv.Itoa(len(*children))
		node := &SubmoduleNode{Record:SubmoduleCapture{Path:entry.Path,GitlinkOID:entry.OID,Handoff:[]byte(relative)}}
		*children = append(*children,node)
		var err error
		node.source, err = openSubmoduleDirectory(source,name)
		if err != nil { return fmt.Errorf("pinning original submodule %q: %w",name,err) }
		identity, err := node.source.Stat(".")
		if err != nil { return err }
		for _, ancestor := range ancestors {
			if os.SameFile(ancestor,identity) { return fmt.Errorf("submodule %q aliases an ancestor repository",name) }
		}
		node.caller, err = captureNativeSubmoduleCaller(parent.parent,node.source,name,f.local)
		if err != nil { return err }
		if err := parent.parent.handoff.Mkdir(relative,0700); err != nil { return err }
		node.handoff, err = parent.parent.handoff.OpenRoot(relative)
		if err != nil { return err }
		command := NativeGoCommand{Caller:node.caller,Argv0:parent.parent.command.Argv0,Files:parent.parent.command.Files}
		node.Index, err = CaptureParentIndex(ctx,command,node.handoff)
		if err != nil { return fmt.Errorf("capturing current submodule index %q: %w",name,err) }
		childWorktree, err := os.Stat(string(node.Index.git.WorkTreeRoot))
		if err != nil { return err }
		if !os.SameFile(identity,childWorktree) { return errors.New("captured child Git worktree differs from pinned original submodule") }
		node.Objects, err = CaptureParentSparse(ctx,node.Index)
		if err != nil { return err }
		node.Owners, err = CaptureParentOwners(ctx,node.Objects,checker)
		if err != nil { return err }
		if err := f.captureChildren(ctx,node.Objects,node.source,checker,append(ancestors,identity),&node.Children); err != nil { return err }
		node.Record.Initialized = true
	}
	return parent.Validate()
}

// Validate observes actual retained root/child custody, not topology/digest approval.
//
// Example: a removed child lock prevents a forest from being handed to consumers.
func (f *SubmoduleForest) Validate() error {
	if f.closed { return errors.New("submodule forest closed") }
	if err := f.parent.Validate(); err != nil { return err }
	identity, err := f.source.Stat(".")
	if err != nil { return err }
	named, err := os.Stat(string(f.parent.parent.git.WorkTreeRoot))
	if err != nil { return err }
	if !os.SameFile(identity,named) { return errors.New("submodule original root binding changed") }
	for _, child := range f.Children { if err := child.Validate(); err != nil { return err } }
	return nil
}

// Validate requires a completed child's actual source/caller/index/object handles.
// It does not verify snapshot aliases/descriptors or claim current C accepts ITA.
//
// Example: Record.Initialized alone is never a substitute for a retained lease.
func (n *SubmoduleNode) Validate() error {
	if n.closed || !n.Record.Initialized || n.source == nil || n.caller == nil || n.Index == nil || n.Objects == nil { return errors.New("submodule node lacks completed actual custody") }
	if err := n.Objects.Validate(); err != nil { return err }
	if err := n.Objects.objects.ctx.Err(); err != nil { return err }
	identity, err := n.source.Stat(".")
	if err != nil { return err }
	working, err := n.caller.directory.Stat()
	if err != nil { return err }
	if !os.SameFile(identity,working) { return errors.New("submodule source/caller directory identity differs") }
	for _, child := range n.Children { if err := child.Validate(); err != nil { return err } }
	return nil
}

// Close releases ONLY owned descendants in reverse order, never borrowed parent.
// All private raw/owner/effect evidence remains; no init/update/checkout/cleanup runs.
//
// Example: the outer owner later closes parent before fresh original clean custody.
func (f *SubmoduleForest) Close() error {
	if f.closed { return nil }
	f.closed = true
	var result error
	for index := len(f.Children)-1; index >= 0; index-- { result = errors.Join(result,f.Children[index].Close()) }
	return result
}

// Close settles descendants before own batch, index lease, caller, handoff, source.
// Failed/partial nodes are safe to close; foreign lock errors stay exposed/retained.
//
// Example: no descriptor/root acquired during a failed child capture is abandoned.
func (n *SubmoduleNode) Close() error {
	if n.closed { return nil }
	n.closed = true
	var result error
	for index := len(n.Children)-1; index >= 0; index-- { result = errors.Join(result,n.Children[index].Close()) }
	if n.Objects != nil { result = errors.Join(result,n.Objects.Close()) }
	if n.Index != nil { result = errors.Join(result,n.Index.Close()) }
	if n.caller != nil { result = errors.Join(result,n.caller.Close()) }
	if n.handoff != nil { result = errors.Join(result,n.handoff.Close()) }
	if n.source != nil { result = errors.Join(result,n.source.Close()) }
	return result
}

// closeFailedSubmoduleForest closes actual owned handles while preserving evidence.
//
// Example: a missing grandchild cannot leak its already captured parent's index lock.
func closeFailedSubmoduleForest(forest *SubmoduleForest,result *error) {
	if *result != nil { *result = errors.Join(*result,forest.Close()) }
}
