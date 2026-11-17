package bootstrap

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// RawIndex retains original entries and extensions without changing semantics.
// Split replacement entries are not merged here: SharedOID identifies the exact
// additional index file whose bytes must accompany this capture.
//
// Example: sparse directory entries and all conflict stages remain represented.
type RawIndex struct {
	Version uint32
	Entries []SemanticEntry
	SharedOID string
	Extensions map[string][]byte
}

// indexDigest computes the repository's index checksum and rejects unknown formats.
//
// Example: a SHA-256 repository uses a 32-byte trailer and 32-byte entry OIDs.
func indexDigest(data []byte, format string) ([]byte, error) {
	switch format {
	case "sha1":
		sum := sha1.Sum(data)
		return sum[:], nil
	case "sha256":
		sum := sha256.Sum256(data)
		return sum[:], nil
	default:
		return nil, fmt.Errorf("unsupported Git object format %q", format)
	}
}

// DecodeRawIndex validates and decodes version 2, 3, or 4 native index bytes.
// It retains exact raw flag words, stages, mode, OID and path bytes. Returned
// paths/extensions reference data, which the caller must keep immutable.
// Unknown mandatory extensions are retained, not falsely interpreted as absent.
//
// Example: split-index link bitmaps stay in Extensions for private Git merging.
func DecodeRawIndex(data []byte, format string) (RawIndex, error) {
	var result RawIndex
	zero, err := indexDigest(nil, format)
	if err != nil { return result, err }
	width := len(zero)
	if len(data) < 12+width || string(data[:4]) != "DIRC" { return result, errors.New("invalid index header") }
	body := data[:len(data)-width]
	digest, err := indexDigest(body, format)
	if err != nil { return result, err }
	if !bytes.Equal(digest, data[len(body):]) { return result, errors.New("index checksum mismatch") }
	result.Version = binary.BigEndian.Uint32(body[4:8])
	if result.Version < 2 || result.Version > 4 { return result, fmt.Errorf("unsupported index version %d", result.Version) }
	count := binary.BigEndian.Uint32(body[8:12])
	position := 12
	var previous []byte
	for i := uint32(0); i < count; i++ {
		start := position
		fixed := 40+width+2
		if len(body)-position < fixed { return result, errors.New("truncated index entry") }
		mode := binary.BigEndian.Uint32(body[position+24:position+28])
		oid := hex.EncodeToString(body[position+40:position+40+width])
		flags := binary.BigEndian.Uint16(body[position+40+width:position+fixed])
		position += fixed
		var extended uint16
		if flags&0x4000 != 0 {
			if result.Version == 2 || len(body)-position < 2 { return result, errors.New("invalid extended index flags") }
			extended = binary.BigEndian.Uint16(body[position:position+2])
			position += 2
		}
		remove := uint64(0)
		if result.Version == 4 {
			for {
				if position >= len(body) { return result, errors.New("truncated index path prefix") }
				part := body[position]
				position++
				if remove > (^uint64(0)>>7)-1 { return result, errors.New("index prefix overflow") }
				remove = (remove<<7)+uint64(part&0x7f)
				if part&0x80 == 0 { break }
				remove++
			}
			if remove > uint64(len(previous)) { return result, errors.New("index prefix exceeds prior path") }
		}
		end := bytes.IndexByte(body[position:], 0)
		if end < 0 { return result, errors.New("unterminated index path") }
		path := body[position:position+end]
		if result.Version == 4 {
			joined := make([]byte, len(previous)-int(remove)+len(path))
			copy(joined, previous[:len(previous)-int(remove)])
			copy(joined[len(previous)-int(remove):], path)
			path = joined
		}
		previous = path
		position += end+1
		if result.Version != 4 {
			position = start+((position-start+7)&^7)
			if position > len(body) { return result, errors.New("truncated index padding") }
		}
		result.Entries = append(result.Entries, SemanticEntry{Path: path, Mode: fmt.Sprintf("%06o", mode), OID: oid, Stage: int((flags>>12)&3), RawFlags: flags, ExtendedFlags: extended})
	}
	result.Extensions = make(map[string][]byte)
	for position < len(body) {
		if len(body)-position < 8 { return result, errors.New("truncated index extension header") }
		name := string(body[position:position+4])
		size := uint64(binary.BigEndian.Uint32(body[position+4:position+8]))
		position += 8
		if size > uint64(len(body)-position) { return result, errors.New("truncated index extension") }
		if _, duplicate := result.Extensions[name]; duplicate { return result, fmt.Errorf("duplicate index extension %q", name) }
		payload := body[position:position+int(size)]
		result.Extensions[name] = payload
		position += int(size)
		if name != "link" { continue }
		if len(payload) < width { return result, errors.New("truncated split-index shared hash") }
		if !bytes.Equal(payload[:width], make([]byte, width)) { result.SharedOID = hex.EncodeToString(payload[:width]) }
	}
	return result, nil
}

// CapturedIndex contains the exact opened original file and its shared dependency.
// Entry semantics in View are raw split entries when a link extension is present;
// a downstream private merger must not mistake them for a complete flat index.
//
// Example: the checker receives Files and never reopens the original index.
type CapturedIndex struct {
	Device uint64
	Inode uint64
	GenerationSHA256 string
	Entries []SemanticEntry
	Files []CapturedFile
	View RawIndex
	SharedView *RawIndex
}

// captureIndexFile opens a selected index once, validates its bytes, and writes
// an exclusive private copy. It does not lock or mutate the original file.
// The caller must already hold source/index/object generation custody.
//
// Example: an original rename after open cannot switch the captured inode.
func captureIndexFile(
	source string,
	target string,
	format string,
) ([]byte, RawIndex, CapturedFile, uint64, uint64, error) {
	var view RawIndex
	var record CapturedFile
	file, err := os.Open(source)
	if err != nil { return nil, view, record, 0, 0, err }
	info, statErr := file.Stat()
	if statErr != nil { return nil, view, record, 0, 0, errors.Join(statErr, file.Close()) }
	if !info.Mode().IsRegular() { return nil, view, record, 0, 0, errors.Join(errors.New("selected index is not regular"), file.Close()) }
	identity, ok := info.Sys().(*syscall.Stat_t)
	if !ok { return nil, view, record, 0, 0, errors.Join(errors.New("index inode identity unavailable"), file.Close()) }
	data, readErr := io.ReadAll(file)
	if err := errors.Join(readErr, file.Close()); err != nil { return nil, view, record, 0, 0, err }
	view, err = DecodeRawIndex(data, format)
	if err != nil { return nil, view, record, 0, 0, err }
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil { return nil, view, record, 0, 0, err }
	_, writeErr := out.Write(data)
	if err := errors.Join(writeErr, out.Close()); err != nil { return nil, view, record, 0, 0, err }
	sum := sha256.Sum256(data)
	record = CapturedFile{Path: []byte(filepath.Base(target)), Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	return data, view, record, uint64(identity.Dev), uint64(identity.Ino), nil
}

// CaptureRawIndex captures one selected original index and exact shared-index
// dependency into an existing exclusively owned empty private directory.
// gitDir is the effective selected repository directory, not filepath.Dir(index).
// Object dependencies/sparse expansion and split merging are separate phases;
// this function never presents incomplete semantic entries as a full view.
//
// Example: custom GIT_INDEX_FILE still resolves sharedindex.<hash> under gitDir.
func CaptureRawIndex(
	indexPath string,
	gitDir string,
	destination string,
	format string,
) (CapturedIndex, error) {
	var result CapturedIndex
	rawDirectory := filepath.Join(destination, "raw-index")
	if err := os.Mkdir(rawDirectory, 0700); err != nil { return result, err }
	_, view, record, device, inode, err := captureIndexFile(indexPath, filepath.Join(rawDirectory, "index"), format)
	if err != nil { return result, err }
	record.Path = []byte("raw-index/index")
	result = CapturedIndex{Device: device, Inode: inode, GenerationSHA256: record.SHA256, Files: []CapturedFile{record}, View: view, Entries: view.Entries}
	if view.SharedOID == "" { return result, nil }
	name := "sharedindex."+view.SharedOID
	data, shared, dependency, _, _, err := captureIndexFile(filepath.Join(gitDir, name), filepath.Join(rawDirectory, name), format)
	if err != nil { return result, fmt.Errorf("capturing split-index dependency: %w", err) }
	width := len(view.SharedOID)/2
	if hex.EncodeToString(data[len(data)-width:]) != view.SharedOID { return result, errors.New("shared-index identity differs from link extension") }
	if shared.SharedOID != "" { return result, errors.New("nested split-index dependency is unsupported") }
	result.SharedView = &shared
	dependency.Path = []byte("raw-index/"+name)
	result.Entries, err = MergeSplitEntries(shared, view, format)
	if err != nil { return result, err }
	result.Files = append(result.Files, dependency)
	return result, nil
}
