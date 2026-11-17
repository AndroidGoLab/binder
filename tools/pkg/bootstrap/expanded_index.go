package bootstrap

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ObjectSource reads hash-verified immutable objects under the original hold.
//
// Example: GitObjects provides a single batch session for sparse trees and blobs.
type ObjectSource interface {
	// Read returns an exact hash-verified object or an error, never a HEAD fallback.
	//
	// Example: Read(treeOID) returns binary tree content.
	Read(oid string) (GitObject, error)
}

// saveCapturedObject writes one immutable object payload to an exclusive path.
//
// Example: objects/<oid>.tree records sparse expansion input, owners/<oid> a blob.
func saveCapturedObject(
	root string,
	relative string,
	data []byte,
) (CapturedFile, error) {
	sum := sha256.Sum256(data)
	record := CapturedFile{Path: []byte(relative), Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	file, err := os.OpenFile(filepath.Join(root, relative), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil { return CapturedFile{}, err }
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil { return CapturedFile{}, err }
	return record, nil
}

// SparseExpansion retains expanded entries and the verified trees supporting them.
//
// Example: the checker validates membership using captured trees without writing.
type SparseExpansion struct {
	Entries []SemanticEntry
	Trees map[string][]byte
}

// ExpandIndexEntries resolves sparse directories without filesystem writes.
// Original entries remain separate; expanded files inherit sparse flags/stage.
//
// Example: validate a handoff using only an immutable captured-tree ObjectSource.
func ExpandIndexEntries(
	entries []SemanticEntry,
	objects ObjectSource,
	format string,
) (SparseExpansion, error) {
	result := SparseExpansion{Trees: make(map[string][]byte)}
	width, err := indexDigest(nil, format)
	if err != nil { return result, err }
	pending := append([]SemanticEntry(nil), entries...)
	for len(pending) != 0 {
		entry := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if entry.Mode != "040000" { result.Entries = append(result.Entries, entry); continue }
		payload, exists := result.Trees[entry.OID]
		if !exists {
			object, err := objects.Read(entry.OID)
			if err != nil { return result, err }
			if object.Kind != "tree" { return result, errors.New("sparse index OID is not a tree") }
			payload = object.Data
			result.Trees[entry.OID] = payload
		}
		for len(payload) != 0 {
			space := bytes.IndexByte(payload, ' ')
			if space < 1 { return result, errors.New("invalid sparse tree mode") }
			mode, err := strconv.ParseUint(string(payload[:space]), 8, 32)
			if err != nil { return result, err }
			payload = payload[space+1:]
			end := bytes.IndexByte(payload, 0)
			if end < 1 || len(payload)-end-1 < len(width) { return result, errors.New("truncated sparse tree member") }
			name := string(payload[:end])
			if strings.Contains(name, "/") || name == "." || name == ".." || name == ".git" { return result, errors.New("invalid sparse tree member name") }
			oid := hex.EncodeToString(payload[end+1:end+1+len(width)])
			payload = payload[end+1+len(width):]
			child := entry
			child.Path = []byte(path.Join(string(entry.Path), name))
			child.Mode = fmt.Sprintf("%06o", mode)
			child.OID = oid
			pending = append(pending, child)
		}
	}
	sort.Sort(semanticOrder(result.Entries))
	return result, nil
}

// ExpandSparseEntries expands and persists supporting trees into an owned handoff.
// It never refreshes or reopens the original index.
//
// Example: the producer records objects/<oid>.tree for independent pure validation.
func ExpandSparseEntries(
	entries []SemanticEntry,
	objects ObjectSource,
	handoff string,
	format string,
) ([]SemanticEntry, []CapturedFile, error) {
	result, err := ExpandIndexEntries(entries, objects, format)
	if err != nil { return nil, nil, err }
	if err := os.Mkdir(filepath.Join(handoff, "objects"), 0700); err != nil { return nil, nil, err }
	var captures []CapturedFile
	for oid, data := range result.Trees {
		record, err := saveCapturedObject(handoff, "objects/"+oid+".tree", data)
		if err != nil { return nil, nil, err }
		captures = append(captures, record)
	}
	return result.Entries, captures, nil
}

// CaptureOwnerBlobs persists required owner blobs from already captured entries.
// required is an exact byte-path set chosen by the consumer's ownership domain.
// ALL stages remain in membership; only regular 100644/100755 entries supply Go
// owner blobs. Symlink/gitlink stages stay metadata, never Go source evidence.
// This collection step does not approve ITA/conflicts; the consumer rejects them.
//
// Example: indexed generated Go owners remain tied to original OIDs after edits.
func CaptureOwnerBlobs(
	entries []SemanticEntry,
	required map[string]struct{},
	objects ObjectSource,
	handoff string,
) ([]OwnerBlob, error) {
	if err := os.Mkdir(filepath.Join(handoff, "owners"), 0700); err != nil { return nil, err }
	if len(required) == 0 { return nil,nil }
	seen := make(map[string]struct{})
	found := make(map[string]struct{}, len(required))
	var captures []OwnerBlob
	for _, entry := range entries {
		name := string(entry.Path)
		if _, needed := required[name]; !needed { continue }
		switch entry.Mode {
		case "100644", "100755":
		case "120000", "160000": continue
		default: return nil, fmt.Errorf("unsupported indexed owner mode for %q", name)
		}
		found[name] = struct{}{}
		if _, duplicate := seen[entry.OID]; duplicate { continue }
		object, err := objects.Read(entry.OID)
		if err != nil { return nil, err }
		if object.Kind != "blob" { return nil, fmt.Errorf("indexed owner %q is not a blob", name) }
		record, err := saveCapturedObject(handoff, "owners/"+entry.OID, object.Data)
		if err != nil { return nil, err }
		captures = append(captures, OwnerBlob{OID: entry.OID, Content: record})
		seen[entry.OID] = struct{}{}
	}
	if len(found) != len(required) { return nil, errors.New("required owner path absent from captured index") }
	return captures, nil
}
