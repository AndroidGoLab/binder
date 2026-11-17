//go:build !linux || (!amd64 && !arm64)

package recovery

import "os"

// openDirectory rejects mutation before directory creation on unsupported hosts.
// Rooted absence recognition is available; claimed-root reads and mutation are explicitly unsupported.
//
// Example: a Windows caller receives ErrUnsupported rather than unsafe os.Rename.
func openDirectory(path string) (*os.File, error) { return nil, ErrUnsupported }

// openChildDirectory reports the missing anchored directory primitive.
//
// Example: no caller can acquire custody through an unsupported backend.
func openChildDirectory(
	parent *os.File,
	name string,
) (*os.File, error) { return nil, ErrUnsupported }

// makeDirectory reports the missing anchored exclusive directory primitive.
//
// Example: unsupported hosts do not create a misleading partial custody tree.
func makeDirectory(
	parent *os.File,
	name string,
	mode os.FileMode,
) error { return ErrUnsupported }

// openExclusive reports the missing anchored no-follow creation primitive.
//
// Example: a portable build cannot silently create through an unpinned pathname.
func openExclusive(
	parent *os.File,
	name string,
	mode os.FileMode,
) (*os.File, error) { return nil, ErrUnsupported }

// openRegular reports the missing captured-inode read primitive.
//
// Example: an unsupported backend never follows a retained symlink.
func openRegular(
	parent *os.File,
	name string,
) (*os.File, error) { return nil, ErrUnsupported }

// renameNoReplace reports the absence of a proven atomic inode-transfer primitive.
//
// Example: no check-then-rename fallback can clobber another producer's output.
func renameNoReplace(
	from *os.File,
	source string,
	to *os.File,
	target string,
) error { return ErrUnsupported }

// pinEntry reports the missing metadata-only captured-inode custody primitive.
//
// Example: portable recognition never manufactures a live captured handle.
func pinEntry(
	parent *os.File,
	name string,
) (*os.File, error) { return nil, ErrUnsupported }

// newRecognitionScope pins the namespace using Go Root on hosts without a claim-read backend.
// Rooted Lstat can report missing controls, but regular claimed controls return
// ErrUnsupported rather than using an unsafe pathname or special-file-capable fallback.
//
// Example: ordinary directories stay visible while copied recovery evidence is preserved with an error.
func newRecognitionScope(dir string) (*recognitionScope,error) {
	root,err:=os.OpenRoot(dir)
	if err!=nil { return nil,err }
	return &recognitionScope{metadataRoot:root},nil
}
