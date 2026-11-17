package bootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
)

// WriteSnapshotInputs publishes the copied full-input record in an owned handoff.
// Byte paths/link targets are base64 in JSON. The file is exclusive and its exact
// bytes are hashed without re-reading or encoding an environment. The outer owner
// establishes immutability/lifetime; a digest is not publication or cleanup authority.
//
// Example: assign the returned descriptor to CaptureManifest.SnapshotInputs.
func WriteSnapshotInputs(
	handoff *os.Root,
	entries []SnapshotEntry,
) (_record CapturedFile, _err error) {
	file, err := handoff.OpenFile("snapshot-inputs.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil { return CapturedFile{}, err }
	defer closeSnapshotFile(file, &_err)
	digest := sha256.New()
	if err := json.NewEncoder(io.MultiWriter(file, digest)).Encode(entries); err != nil { return CapturedFile{}, err }
	info, err := file.Stat()
	if err != nil { return CapturedFile{}, err }
	return CapturedFile{Path: []byte("snapshot-inputs.json"), Size: info.Size(), SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
}
