package bootstrap

// HandoffVersion identifies the proposed candidate wire schema, not its approval.
//
// Example: reject a manifest with an unknown version before reading owner blobs.
const HandoffVersion = 1

// CapturedFile binds bytes relative to a privately owned handoff directory.
// Path is a byte array so JSON uses base64 rather than replacing invalid UTF-8.
// Size and digest refer to captured regular-file content, not symlink targets.
//
// Example: raw-index/index and raw-index/sharedindex.<hex> are separate records.
type CapturedFile struct {
	Path []byte `json:"path"`
	Size int64 `json:"size"`
	SHA256 string `json:"sha256"`
}

// OriginalGitContext describes selected repository/index context at capture time.
// It records effective caller-selected paths, never assumes source/.git/index.
// Device and inode describe the opened index file; they grant no authority and
// are not substitutes for the digest or the coordinated source/object hold.
//
// Example: linked worktree gitdir and common object directory remain distinct.
type OriginalGitContext struct {
	GitDir []byte `json:"git_dir"`
	CommonDir []byte `json:"common_dir"`
	IndexPath []byte `json:"index_path"`
	WorkTreeRoot []byte `json:"work_tree_root"`
	Prefix []byte `json:"prefix"`
	IndexDevice uint64 `json:"index_device"`
	IndexInode uint64 `json:"index_inode"`
	ObjectFormat string `json:"object_format"`
}

// SemanticEntry retains original stage and both index flag words explicitly.
// RawFlags and ExtendedFlags must be extracted from the captured generation,
// never inferred from membership.z or a fresh query of the original index.
// The checker can reject unsupported semantics contextually without losing them.
//
// Example: intent-to-add may have a nonzero empty-blob OID and still set a flag.
type SemanticEntry struct {
	Path []byte `json:"path"`
	Mode string `json:"mode"`
	OID string `json:"oid"`
	Stage int `json:"stage"`
	RawFlags uint16 `json:"raw_flags"`
	ExtendedFlags uint16 `json:"extended_flags"`
}

// OwnerBlob binds captured raw indexed content to its repository object ID.
// The consumer checks both SHA256 content identity and the Git blob object hash.
// An entry with mode 160000 addresses a commit and must not create an OwnerBlob.
//
// Example: owners/<oid> is content, not a dangling reference to original objects.
type OwnerBlob struct {
	OID string `json:"oid"`
	Content CapturedFile `json:"content"`
}

// SubmoduleCapture preserves a superproject gitlink and its distinct local view.
// Initialized false records unavailable local content explicitly; it is not an
// empty successful source snapshot. Handoff is a safe relative owned directory.
//
// Example: nested submodules recursively contain their own complete manifest.
type SubmoduleCapture struct {
	Path []byte `json:"path"`
	GitlinkOID string `json:"gitlink_oid"`
	Initialized bool `json:"initialized"`
	Handoff []byte `json:"handoff"`
}

// CaptureManifest is the candidate data contract for ONE original generation.
// This schema supplies no capture implementation and grants no publication or
// cleanup authority. Its custody owner must supply/validate every referenced
// file before the checker runs. RawIndex includes shared-index dependencies;
// Objects includes captured sparse-expansion/owner dependencies, not alternate
// pointers or promisor references. Entries preserves pre-expansion semantics;
// Membership is an expanded, byte-safe stage stream for actual checker use.
// Seed records bind the explicit source seed in the SAME eventual snapshot.
//
// Example: manifest.json is non-secret descriptive data; native caller env is
// deliberately absent and stays inside the launcher's process custody.
type CaptureManifest struct {
	Version int `json:"version"`
	OriginalPhysical []byte `json:"original_physical"`
	OriginalReadOnlyAlias []byte `json:"original_read_only_alias"`
	OriginalDevice uint64 `json:"original_device"`
	OriginalInode uint64 `json:"original_inode"`
	Snapshot []byte `json:"snapshot"`
	Git OriginalGitContext `json:"git"`
	IndexGenerationSHA256 string `json:"index_generation_sha256"`
	RawIndex []CapturedFile `json:"raw_index"`
	Objects []CapturedFile `json:"objects"`
	Entries []SemanticEntry `json:"entries"`
	Membership CapturedFile `json:"membership"`
	Owners []OwnerBlob `json:"owners"`
	Seed []CapturedFile `json:"seed"`
	Submodules []SubmoduleCapture `json:"submodules"`
}
