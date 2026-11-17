package recovery

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// JournalRecord is descriptive evidence, never an operation to replay.
// Path is raw bytes encoded by JSON as base64, avoiding Unicode normalization.
//
// Example: an interrupted CAPTURE INTENT does not establish whether the inode moved.
type JournalRecord struct {
	Sequence int
	Phase string
	Operation string
	Path []byte
	Error string
}

// RetainedEntry describes one immediate entry without reading or descending into it.
// Name preserves raw bytes; presentation should quote it rather than treat it as text.
//
// Example: unknown files, dangling links, and captured directories remain opaque.
type RetainedEntry struct {
	Name string
	Mode os.FileMode
	Size int64
}

// Inspection describes intent, immediate retained objects, and journal uncertainty.
// OriginalPath is the historical requested path, not proof its parent still has that
// binding. RetainedRoot is the inspected location, not live custody or a GC capability.
// No result asserts that writers stopped or future writes reach the public pathname.
//
// Example: a checker prints quoted locations and ambiguities for owner-directed investigation.
type Inspection struct {
	Declaration Declaration
	Publication PublicationEvidence
	OriginalPath string
	RetainedRoot string
	Entries []RetainedEntry
	Journal []JournalRecord
	Ambiguities []string
}

// Inspect uses the sole declaration and framed-journal decoders without replay or repair.
// Payload bytes are never read. Partial/corrupt frames and slot discrepancies are
// reported as ambiguities while unknown entries remain untouched. I/O errors return
// any description already collected alongside a contextual error.
//
// Example: owner investigation can distinguish historical intent from retained current objects.
func Inspect(dir string) (inspection Inspection,result error) {
	inspection.RetainedRoot=dir
	before,err:=os.Lstat(dir)
	if err!=nil { return inspection,err }
	if !before.IsDir() { return inspection,fmt.Errorf("inspect %s: not a real directory",dir) }
	root,err:=os.Open(dir)
	if err!=nil { return inspection,err }
	// Inspection releases only its read-only descriptor, never a filesystem entry.
	defer func(){ result=errors.Join(result,root.Close()) }()
	opened,err:=root.Stat()
	if err!=nil || !os.SameFile(before,opened) { return inspection,errors.Join(ErrConflict,err) }
	inspection,result=inspectOpened(root,dir)
	current,err:=os.Lstat(dir)
	if err!=nil || !os.SameFile(before,current) { return inspection,errors.Join(result,ErrConflict,fmt.Errorf("inspection root binding changed or unknown: %s",dir),err) }
	return inspection,result
}

// decodeJournal preserves the complete valid prefix and reports an uninterpretable tail.
// Length and digest delimit frames; unknown phases/operations remain visible records.
// No parser output confers replay, restore, ownership, or retirement authority.
//
// Example: crash-truncated final frames remain ambiguous instead of becoming successful results.
func decodeJournal(
	data []byte,
	expectedPath []byte,
	ambiguities []string,
) ([]JournalRecord,[]string) {
	var records []JournalRecord
	for len(data)>0 {
		// frameHeaderSize covers length, two spaces, and the SHA256 hex digest.
		//
		// Example: the newline is checked after the exact declared JSON byte length.
		const frameHeaderSize=74
		if len(data)<frameHeaderSize { ambiguities=append(ambiguities,"partial journal frame header"); break }
		length,err:=strconv.ParseUint(string(data[:8]),16,32)
		if err!=nil || data[8]!=' ' || data[73]!=' ' { ambiguities=append(ambiguities,"malformed journal frame header"); break }
		if len(data)==frameHeaderSize || length>uint64(len(data)-frameHeaderSize-1) { ambiguities=append(ambiguities,"partial journal frame body"); break }
		end:=frameHeaderSize+int(length)
		if data[end]!='\n' { ambiguities=append(ambiguities,"journal frame missing terminator"); break }
		digest:=sha256.Sum256(data[frameHeaderSize:end])
		var framedDigest [32]byte
		if _,err:=hex.Decode(framedDigest[:],data[9:73]); err!=nil || digest!=framedDigest { ambiguities=append(ambiguities,"journal frame digest mismatch"); break }
		var record JournalRecord
		if err:=decodeWire(data[frameHeaderSize:end],&record); err!=nil { ambiguities=append(ambiguities,fmt.Sprintf("unreadable journal record: %v",err)); break }
		if record.Sequence!=len(records)+1 { ambiguities=append(ambiguities,"journal sequence discontinuity") }
		if !bytes.Equal(record.Path,expectedPath) { ambiguities=append(ambiguities,"journal path does not match declared byte identity") }
		records=append(records,record)
		data=data[end+1:]
	}
	return records,ambiguities
}

// checkSlots compares only known recorded transitions with immediate entry metadata.
// Disagreements are reported, never repaired. Error results and incomplete intents
// prevent a journal from being mistaken for a complete filesystem transaction.
//
// Example: a moved staged slot is preserved as an unknown entry and flagged as ambiguous.
func (inspection *Inspection) checkSlots() {
	captured,staged,validated:=false,false,false
	pending:=""
	uncertain:=false
	for _,record:=range inspection.Journal {
		known:=record.Operation=="DECLARE" || record.Operation=="CAPTURE" || record.Operation=="RESTORE" || record.Operation=="STAGE" || record.Operation=="VALIDATE" || record.Operation=="PUBLISH"
		if !known { inspection.Ambiguities=append(inspection.Ambiguities,"unknown journal operation "+record.Operation); uncertain=true; continue }
		switch record.Phase {
		case "INTENT":
			if pending!="" || record.Operation=="DECLARE" || record.Operation=="VALIDATE" { inspection.Ambiguities=append(inspection.Ambiguities,"unexpected or overlapping journal intent"); uncertain=true }
			pending=record.Operation
		case "RESULT":
			if record.Error!="" { inspection.Ambiguities=append(inspection.Ambiguities,fmt.Sprintf("%s reported error: %s",record.Operation,record.Error)); uncertain=true }
			if record.Operation!="DECLARE" && record.Operation!="VALIDATE" && pending!=record.Operation { inspection.Ambiguities=append(inspection.Ambiguities,"journal result lacks matching intent"); uncertain=true }
			if pending==record.Operation { pending="" }
			if record.Error!="" { continue }
			switch record.Operation {
			case "DECLARE":
				if record.Sequence!=1 { inspection.Ambiguities=append(inspection.Ambiguities,"declaration result is not the initial record") }
			case "CAPTURE":
				if captured || inspection.Declaration.Action==Create { inspection.Ambiguities=append(inspection.Ambiguities,"capture result violates declared operation state") }
				captured=true
			case "RESTORE":
				if !captured { inspection.Ambiguities=append(inspection.Ambiguities,"restore result has no recorded captured inode") }
				captured=false
				validated=false
			case "STAGE":
				if staged || inspection.Declaration.Action==Remove { inspection.Ambiguities=append(inspection.Ambiguities,"stage result violates declared operation state") }
				staged=true
			case "VALIDATE":
				if !captured { inspection.Ambiguities=append(inspection.Ambiguities,"validation result has no recorded capture") }
				validated=true
			case "PUBLISH":
				if !staged || inspection.Declaration.Action==Remove || (inspection.Declaration.Action==Replace && !validated) { inspection.Ambiguities=append(inspection.Ambiguities,"publish result violates declared operation state") }
				staged=false
			}
		default:
			inspection.Ambiguities=append(inspection.Ambiguities,"unknown journal phase "+record.Phase)
			uncertain=true
		}
	}
	if len(inspection.Journal)==0 { inspection.Ambiguities=append(inspection.Ambiguities,"journal has no complete records"); uncertain=true }
	if pending!="" { inspection.Ambiguities=append(inspection.Ambiguities,pending+" intent has no durable result"); uncertain=true }
	if uncertain { return }
	var actualCaptured,actualStaged *RetainedEntry
	for index:=range inspection.Entries {
		entry:=&inspection.Entries[index]
		switch entry.Name {
		case "captured": actualCaptured=entry
		case "staged": actualStaged=entry
		}
	}
	if captured!=(actualCaptured!=nil) { inspection.Ambiguities=append(inspection.Ambiguities,"captured slot does not match recorded state") }
	if staged!=(actualStaged!=nil) { inspection.Ambiguities=append(inspection.Ambiguities,"staged slot does not match recorded state") }
	if actualStaged!=nil && !actualStaged.Mode.IsRegular() { inspection.Ambiguities=append(inspection.Ambiguities,"staged slot is nonregular") }
	if validated && actualCaptured!=nil && !actualCaptured.Mode.IsRegular() { inspection.Ambiguities=append(inspection.Ambiguities,"validated captured slot is nonregular") }
}

// inspectOpened describes controls, immediate entries, and journal from one owned root.
// The caller retains descriptor custody and checks the requested logical binding;
// this helper never reopens the directory pathname to obtain any control content.
//
// Example: a temporary logical-root replacement cannot mix foreign intent with original slots.
func inspectOpened(
	root *os.File,
	dir string,
) (inspection Inspection,result error) {
	inspection.RetainedRoot=dir
	controls:=&pinnedControls{root:root}
	// Validate every held control before releasing its metadata pin, including on partial I/O failure.
	defer func(){ result=errors.Join(result,controls.Validate(),controls.Close()) }()
	m,err:=decodeRecoveryManifest(dir,controls)
	if err!=nil { return inspection,err }
	if m==nil { return inspection,fmt.Errorf("inspect %s: %w",dir,os.ErrNotExist) }
	inspection.Declaration=m.Intent
	inspection.Publication=m.Publication
	inspection.OriginalPath=filepath.Join(string(m.OriginalParent),m.Intent.Path)
	entries,err:=root.Readdir(-1)
	if err!=nil { return inspection,err }
	var journalIdentity os.FileInfo
	for _,entry:=range entries {
		inspection.Entries=append(inspection.Entries,RetainedEntry{Name:entry.Name(),Mode:entry.Mode(),Size:entry.Size()})
		if entry.Name()=="journal" { journalIdentity=entry }
	}
	if journalIdentity==nil || !journalIdentity.Mode().IsRegular() {
		inspection.Ambiguities=append(inspection.Ambiguities,"journal missing or nonregular; no operation state can be inferred")
		return inspection,nil
	}
	journal,err:=openRegular(root,"journal")
	if err!=nil { return inspection,fmt.Errorf("inspect journal %s: %w",dir,err) }
	identity,statErr:=journal.Stat()
	if statErr!=nil || !os.SameFile(journalIdentity,identity) { return inspection,errors.Join(ErrConflict,statErr,journal.Close()) }
	// journalInspectionLimit bounds reads of unknown/corrupt evidence without deleting it.
	//
	// Example: an oversized journal is explicitly incomplete, never silently truncated as valid.
	const journalInspectionLimit=8<<20
	data,readErr:=io.ReadAll(io.LimitReader(journal,journalInspectionLimit+1))
	if err:=errors.Join(readErr,journal.Close()); err!=nil { return inspection,err }
	if len(data)>journalInspectionLimit {
		data=data[:journalInspectionLimit]
		inspection.Ambiguities=append(inspection.Ambiguities,"journal exceeds inspection bound; unread evidence preserved")
	}
	inspection.Journal,inspection.Ambiguities=decodeJournal(data,[]byte(m.Intent.Path),inspection.Ambiguities)
	inspection.checkSlots()
	return inspection,nil
}
