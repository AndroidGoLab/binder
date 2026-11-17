package bootstrap

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// ParentOwnerCapture contains descriptive records from the same expanded generation.
// Metadata is the COMPLETE all-stage/all-mode membership, not a stage-zero owner
// approximation. Selected is C's byte-path domain; Blobs includes only its selected
// regular stages. All returned slices/maps are borrowed immutable data, not custody.
//
// Example: mixed symlink/gitlink stages remain metadata without Go blob evidence.
type ParentOwnerCapture struct {
	Candidates CapturedFile
	Metadata []SemanticEntry
	Selected map[string]struct{}
	Blobs []OwnerBlob
}

// CaptureParentOwners invokes the ACTUAL supplied compiled canonical C selector.
// The runtime owns checker binary/source equivalence, native caller/env/cwd/Files,
// deadline and effects. Metadata never authenticates a wrapper or grants admission.
// The SAME live object session/parent lease/root remain borrowed through all blob
// reads; the caller closes objects before parent resources even after failure.
//
// Example: no Go compiler, Git index extraction, HEAD or owner-domain clone is used.
func CaptureParentOwners(
	ctx context.Context,
	live *ParentObjectCapture,
	checker NativeGoCommand,
) (capture ParentOwnerCapture, result error) {
	if live == nil { return ParentOwnerCapture{}, errors.New("owner capture requires actual live objects and parent custody") }
	if err := live.Validate(); err != nil { return ParentOwnerCapture{},err }
	if live.objects.closed || live.objects.failed { return ParentOwnerCapture{},errors.New("owner object batch is closed or failed") }
	if err := live.objects.ctx.Err(); err != nil { return ParentOwnerCapture{},err }
	if err := ctx.Err(); err != nil { return ParentOwnerCapture{},err }
	// Candidate publication is exclusive and rooted in the ACTUAL held handoff.
	// There is no retry/overwrite or stage/mode filtering before canonical C.
	candidates, err := writeOwnerCandidates(live.parent.handoff,live.entries)
	if err != nil { return ParentOwnerCapture{},err }
	output, err := live.parent.handoff.Open(".")
	if err != nil { return ParentOwnerCapture{},err }
	// Join the actual descriptor-close error and return NO partial record on error.
	defer func() {
		result = errors.Join(result,output.Close())
		if result != nil { capture = ParentOwnerCapture{} }
	}()
	// /proc/PID/fd/N alone is a symlink. The /. directory endpoint also satisfies
	// C's Lstat(root.Name()) directory binding test, without using Root.Name as
	// authority. Descriptor stays held through the selector AND all blob writes.
	handoff := fmt.Sprintf("/proc/%d/fd/%d/.",os.Getpid(),output.Fd())
	identity, err := os.Stat(handoff)
	if err != nil { return ParentOwnerCapture{},err }
	if !os.SameFile(live.parent.handoffIdentity,identity) { return ParentOwnerCapture{},errors.New("owner handoff descriptor binding changed") }
	if err := live.Validate(); err != nil { return ParentOwnerCapture{},err }
	selection, err := checker.Output(ctx,"-internal-select-owners","-handoff",handoff)
	if err != nil { return ParentOwnerCapture{},fmt.Errorf("canonical owner selector: %w",err) }
	if err := live.Validate(); err != nil { return ParentOwnerCapture{},err }
	selected, err := parseOwnerSelection(selection)
	if err != nil { return ParentOwnerCapture{},err }
	blobs, err := CaptureOwnerBlobs(live.entries,selected,live,handoff)
	if err != nil { return ParentOwnerCapture{},err }
	if err := live.Validate(); err != nil { return ParentOwnerCapture{},err }
	if err := live.objects.ctx.Err(); err != nil { return ParentOwnerCapture{},err }
	finalIdentity, err := os.Stat(handoff)
	if err != nil { return ParentOwnerCapture{},err }
	if !os.SameFile(identity,finalIdentity) { return ParentOwnerCapture{},errors.New("owner handoff descriptor binding changed after capture") }
	return ParentOwnerCapture{Candidates:candidates,Metadata:live.entries,Selected:selected,Blobs:blobs},nil
}

// writeOwnerCandidates records exactly C's []SemanticEntry JSON input EXCL.
// Paths are raw byte slices/base64, flags/stages untouched; no environment is
// serialized. Hash/size bind written bytes, not process/owner/publication authority.
//
// Example: a failed prior selection leaves evidence, never silently overwritten.
func writeOwnerCandidates(
	handoff *os.Root,
	entries []SemanticEntry,
) (_ CapturedFile, result error) {
	file, err := handoff.OpenFile("owner-candidates.json",os.O_WRONLY|os.O_CREATE|os.O_EXCL,0600)
	if err != nil { return CapturedFile{},err }
	defer closeSnapshotFile(file,&result)
	digest := sha256.New()
	if err := json.NewEncoder(io.MultiWriter(file,digest)).Encode(entries); err != nil { return CapturedFile{},err }
	info, err := file.Stat()
	if err != nil { return CapturedFile{},err }
	return CapturedFile{Path:[]byte("owner-candidates.json"),Size:info.Size(),SHA256:hex.EncodeToString(digest.Sum(nil))},nil
}

// parseOwnerSelection validates only the agreed byte-safe WIRE format, not C's
// Go/native/domain policy. Every nonempty path terminates in NUL and appears once;
// CaptureOwnerBlobs joins membership and requires an actual matching regular stage.
//
// Example: an empty successful stream represents no selected paths, not a fallback.
func parseOwnerSelection(output []byte) (map[string]struct{},error) {
	if len(output) == 0 { return nil,nil }
	selected := make(map[string]struct{})
	for len(output) != 0 {
		end := bytes.IndexByte(output,0)
		if end < 0 { return nil,errors.New("owner selector output lacks final NUL") }
		if end == 0 { return nil,errors.New("owner selector emitted empty path") }
		path := string(output[:end])
		if _, duplicate := selected[path]; duplicate { return nil,errors.New("owner selector emitted duplicate path") }
		selected[path] = struct{}{}
		output = output[end+1:]
	}
	return selected,nil
}
