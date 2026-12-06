package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

const (
	// ownerCandidatesFile is the candidate record written into a handoff directory.
	//
	// Example: bootstrap capture writes handoff/owner-candidates.json before selection.
	ownerCandidatesFile = "owner-candidates.json"
	// nativeImplsPrefix marks handwritten native sources that generators never own.
	//
	// Example: native_impls/foo.go is excluded from generated ownership.
	nativeImplsPrefix = "native_impls/"
	// goSourceSuffix identifies Go source paths in the owner domain.
	//
	// Example: owner.go is a candidate while README.md is not.
	goSourceSuffix = ".go"
	// maxIndexStage is the highest Git index merge stage.
	//
	// Example: stage 3 holds "theirs" during a conflicted merge.
	maxIndexStage = 3
)

// indexMode is a Git index entry mode in its canonical octal spelling.
//
// Example: 100644 is a non-executable regular file.
type indexMode string

const (
	// indexModeRegular is a non-executable regular file.
	//
	// Example: ordinary Go source.
	indexModeRegular indexMode = "100644"
	// indexModeExecutable is an executable regular file.
	//
	// Example: a checked-in script.
	indexModeExecutable indexMode = "100755"
	// indexModeSymlink is a symbolic link whose blob is its target.
	//
	// Example: an alias pointing at native_impls/.
	indexModeSymlink indexMode = "120000"
	// indexModeGitlink is a submodule commit reference.
	//
	// Example: a nested repository at child/.
	indexModeGitlink indexMode = "160000"
)

// ownerCandidate is one index record of the bootstrap owner-candidate wire format.
// Path is raw bytes (base64 in JSON) so non-UTF-8 names survive.
//
// Example: {"path":"b3duZXIuZ28=","mode":"100644","oid":"…","stage":0}.
type ownerCandidate struct {
	Path          []byte    `json:"path"`
	Mode          indexMode `json:"mode"`
	OID           string    `json:"oid"`
	Stage         int       `json:"stage"`
	RawFlags      uint16    `json:"raw_flags"`
	ExtendedFlags uint16    `json:"extended_flags"`
}

// OwnerCandidateError reports an index record the owner selector cannot accept.
//
// Example: an unexpanded sparse directory entry with mode 040000.
type OwnerCandidateError struct {
	Index  int
	Path   []byte
	Reason string
}

// Error describes the rejected record.
//
// Example: "owner candidate 1 (\"unexpanded\"): unsupported mode 040000".
func (e OwnerCandidateError) Error() string {
	return fmt.Sprintf("owner candidate %d (%q): %s", e.Index, e.Path, e.Reason)
}

// selectOwners writes the Go owner domain of a handoff's candidates to out.
// Every record is validated before any output, so a rejection emits nothing.
// Each selected path is written once, followed by NUL, in byte order.
//
// Example: check-generated -internal-select-owners -handoff /proc/PID/fd/N/.
func selectOwners(
	handoff string,
	out io.Writer,
) error {
	info, err := os.Lstat(handoff)
	if err != nil {
		return fmt.Errorf("owner handoff: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("owner handoff %q is not a directory", handoff)
	}
	data, err := os.ReadFile(filepath.Join(handoff, ownerCandidatesFile))
	if err != nil {
		return fmt.Errorf("reading owner candidates: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var candidates []ownerCandidate
	if err := decoder.Decode(&candidates); err != nil {
		return fmt.Errorf("decoding owner candidates: %w", err)
	}
	selected, err := ownerDomain(candidates)
	if err != nil {
		return err
	}
	var output bytes.Buffer
	for _, path := range selected {
		output.WriteString(path)
		output.WriteByte(0)
	}
	_, err = out.Write(output.Bytes())
	return err
}

// ownerDomain validates all candidates and returns sorted owned Go paths.
// A path is owned when it is Go source outside native_impls/ with at least one
// regular-file stage; symlink and gitlink stages remain metadata only.
//
// Example: a conflicted path with regular and symlink stages is selected once.
func ownerDomain(candidates []ownerCandidate) ([]string, error) {
	owned := make(map[string]struct{})
	for i, candidate := range candidates {
		if len(candidate.Path) == 0 {
			return nil, OwnerCandidateError{Index: i, Path: candidate.Path, Reason: "empty path"}
		}
		if bytes.IndexByte(candidate.Path, 0) >= 0 {
			return nil, OwnerCandidateError{Index: i, Path: candidate.Path, Reason: "path contains NUL"}
		}
		if candidate.Stage < 0 || candidate.Stage > maxIndexStage {
			return nil, OwnerCandidateError{Index: i, Path: candidate.Path, Reason: fmt.Sprintf("invalid stage %d", candidate.Stage)}
		}
		switch candidate.Mode {
		case indexModeRegular, indexModeExecutable:
		case indexModeSymlink, indexModeGitlink:
			continue
		default:
			return nil, OwnerCandidateError{Index: i, Path: candidate.Path, Reason: fmt.Sprintf("unsupported mode %s", candidate.Mode)}
		}
		path := string(candidate.Path)
		if !bytes.HasSuffix(candidate.Path, []byte(goSourceSuffix)) || bytes.HasPrefix(candidate.Path, []byte(nativeImplsPrefix)) {
			continue
		}
		owned[path] = struct{}{}
	}
	paths := make([]string, 0, len(owned))
	for path := range owned {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths, nil
}
