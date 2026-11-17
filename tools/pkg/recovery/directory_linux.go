//go:build linux && (amd64 || arm64)

package recovery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// openDirectory pins an existing parent, rejecting symlinks in every component.
//
// Example: replacing the parent's pathname later cannot redirect live custody.
func openDirectory(path string) (*os.File, error) {
	absolute, err := filepath.Abs(path)
	if err != nil { return nil, err }
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil { return nil, err }
	current := os.NewFile(uintptr(fd), "/")
	for _, component := range strings.Split(strings.TrimPrefix(absolute, "/"), "/") {
		if component == "" { continue }
		next, openErr := openChildDirectory(current, component)
		closeErr := current.Close()
		if err := errors.Join(openErr, closeErr); err != nil {
			if next != nil { err = errors.Join(err, next.Close()) }
			return nil, err
		}
		current = next
	}
	return current, nil
}

// openChildDirectory pins one non-symlink child directory relative to an owned fd.
//
// Example: a private recovery subtree remains anchored across ancestor renames.
func openChildDirectory(
	parent *os.File,
	name string,
) (*os.File, error) {
	fd, err := syscall.Openat(int(parent.Fd()), name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil { return nil, fmt.Errorf("open directory %s: %w", name, err) }
	return os.NewFile(uintptr(fd), name), nil
}

// makeDirectory creates a fresh child without adopting or reusing existing entries.
//
// Example: an improbable random collision fails instead of reusing foreign custody.
func makeDirectory(
	parent *os.File,
	name string,
	mode os.FileMode,
) error {
	return syscall.Mkdirat(int(parent.Fd()), name, uint32(mode.Perm()))
}

// openExclusive creates a new regular inode without following any existing entry.
//
// Example: declaration and staged slots can never overwrite unknown content.
func openExclusive(
	parent *os.File,
	name string,
	mode os.FileMode,
) (*os.File, error) {
	fd, err := syscall.Openat(int(parent.Fd()), name, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, uint32(mode.Perm()))
	if err != nil { return nil, err }
	return os.NewFile(uintptr(fd), name), nil
}

// pinEntry retains metadata-only custody of the actual inode without following links.
//
// Example: a captured directory or dangling symlink remains inspectable by identity.
func pinEntry(
	parent *os.File,
	name string,
) (*os.File, error) {
	// openPath is the Linux metadata-only open flag.
	//
	// Example: inspecting a device node does not activate its driver.
	const openPath = 0x200000
	fd, err := syscall.Openat(int(parent.Fd()), name, openPath|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil { return nil, err }
	return os.NewFile(uintptr(fd), name), nil
}

// openRegular rejects links, directories, devices, and FIFOs without blocking.
// O_PATH first inspects type without activating a device; reopening the pinned inode
// via procfs then verifies identity. A missing procfs is an explicit unsupported
// primitive, not permission to open an unverified special file.
//
// Example: a captured FIFO is retained and returned as a type mismatch.
func openRegular(
	parent *os.File,
	name string,
) (*os.File, error) {
	pinned, err := pinEntry(parent, name)
	if err != nil { return nil, err }
	info, statErr := pinned.Stat()
	if statErr != nil { return nil, errors.Join(statErr, pinned.Close()) }
	if !info.Mode().IsRegular() { return nil, errors.Join(ErrPreimage, pinned.Close()) }
	f, openErr := os.Open(fmt.Sprintf("/proc/self/fd/%d", pinned.Fd()))
	if openErr != nil { return nil, errors.Join(ErrUnsupported, openErr, pinned.Close()) }
	opened, statErr := f.Stat()
	closeErr := pinned.Close()
	if statErr != nil || !os.SameFile(info, opened) {
		return nil, errors.Join(ErrPreimage, statErr, closeErr, f.Close())
	}
	if closeErr != nil { return nil, errors.Join(closeErr, f.Close()) }
	return f, nil
}

// renameNoReplace moves the actual source inode atomically without replacing peers.
// Linux renameat2 with RENAME_NOREPLACE is essential; unavailable kernels/filesystems
// are explicit errors. There is no check-then-rename or link/unlink emulation.
//
// Example: captured symlinks and directories are moved without following them.
func renameNoReplace(
	from *os.File,
	source string,
	to *os.File,
	target string,
) error {
	sourcePtr, err := syscall.BytePtrFromString(source)
	if err != nil { return err }
	targetPtr, err := syscall.BytePtrFromString(target)
	if err != nil { return err }
	_, _, errno := syscall.Syscall6(renameat2Number, from.Fd(), uintptr(unsafe.Pointer(sourcePtr)), to.Fd(), uintptr(unsafe.Pointer(targetPtr)), 1, 0)
	switch errno {
	case 0:
		return nil
	case syscall.EEXIST, syscall.ENOTEMPTY:
		return errors.Join(ErrConflict, errno)
	case syscall.ENOSYS, syscall.EOPNOTSUPP, syscall.EINVAL:
		return errors.Join(ErrUnsupported, errno)
	default:
		return errno
	}
}

// newRecognitionScope pins a directory with one descriptor before reading its controls.
// O_DIRECTORY prevents FIFO/device activation; O_NOFOLLOW rejects a final root alias.
// Ancestor resolution is unchanged from the caller's original pathname semantics.
//
// Example: a root moved after this open remains the same directory object for recognition.
func newRecognitionScope(dir string) (*recognitionScope,error) {
	fd,err:=syscall.Open(dir,syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW,0)
	if err!=nil { return nil,err }
	return &recognitionScope{directory:os.NewFile(uintptr(fd),dir)},nil
}
