package bootstrap

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Rooted target resolution retains the existing os.Root symlink expansion budget.
//
// Example: a self-link fails instead of spinning or increasing the old traversal limit.
const (
	snapshotTargetSymlinkLimit = 8
)

// snapshotLinkDirectory keeps actual directory custody until a target walk leaves it.
//
// Example: dotdot pops a real resolved directory, not a lexically cleaned link name.
type snapshotLinkDirectory struct {
	root *os.Root
	identity fs.FileInfo
}

// snapshotLinkResolver follows only one link target, never enumerating payload data.
// Its first directory is borrowed; every additional root is owned and closed.
//
// Example: recovery role is checked before looking up a child within that directory.
type snapshotLinkResolver struct {
	directories []snapshotLinkDirectory
	links int
}

// checkLinkTarget resolves real path components with canonical recovery admission.
// It never Stats an entire unchecked path through an opaque retained subtree.
//
// Example: ordinary native aliases survive while route/recovery/payload fails early.
func (c *snapshotCopy) checkLinkTarget(
	relative string,
	target string,
) (_err error) {
	if target == "" || filepath.IsAbs(target) { return fmt.Errorf("snapshot link %q has empty or absolute target", relative) }
	identity, err := c.source.Stat(".")
	if err != nil { return err }
	resolver := snapshotLinkResolver{directories: []snapshotLinkDirectory{{root:c.source, identity:identity}}}
	defer resolver.close(&_err)
	path := target
	if parent := filepath.Dir(relative); parent != "." { path = parent+string(filepath.Separator)+target }
	if err := resolver.resolve(path); err != nil { return fmt.Errorf("snapshot link %q target: %w", relative, err) }
	return nil
}

// close releases only roots opened by this resolver, never the borrowed source.
//
// Example: a malformed recovery claim still releases every retained ancestor handle.
func (r *snapshotLinkResolver) close(result *error) {
	for index := len(r.directories)-1; index > 0; index-- {
		*result = errors.Join(*result, r.directories[index].root.Close())
	}
}

// resolve processes target expansion before dotdot and checks every actual ancestor.
//
// Example: symlink/../file is interpreted using the symlink's real target directory.
func (r *snapshotLinkResolver) resolve(path string) error {
	pending := strings.Split(path, string(filepath.Separator))
	for len(pending) != 0 {
		current := &r.directories[len(r.directories)-1]
		retained, err := checkSnapshotDirectory(current.root, current.identity)
		if err != nil { return err }
		if retained { return errors.New("link target enters declared recovery subtree") }
		name := pending[0]
		pending = pending[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			if len(r.directories) == 1 { return errors.New("link target escapes snapshot root") }
			last := r.directories[len(r.directories)-1].root
			r.directories = r.directories[:len(r.directories)-1]
			if err := last.Close(); err != nil { return err }
			continue
		}
		info, err := current.root.Lstat(name)
		if err != nil { return err }
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			r.links++
			if r.links > snapshotTargetSymlinkLimit { return errors.New("snapshot link target has too many symlink expansions") }
			target, err := current.root.Readlink(name)
			if err != nil { return err }
			if target == "" || filepath.IsAbs(target) { return errors.New("link target expansion is empty or absolute") }
			observed, err := current.root.Lstat(name)
			if err != nil { return err }
			if observed.Mode()&os.ModeSymlink == 0 || !os.SameFile(info, observed) { return errors.New("link target inode changed during resolution") }
			confirmed, err := current.root.Readlink(name)
			if err != nil { return err }
			if confirmed != target { return errors.New("link target changed during resolution") }
			pending = append(strings.Split(target, string(filepath.Separator)), pending...)
		case info.IsDir():
			child, err := current.root.OpenRoot(name)
			if err != nil { return err }
			r.directories = append(r.directories, snapshotLinkDirectory{root:child})
			held, err := child.Stat(".")
			if err != nil { return err }
			if !os.SameFile(info, held) { return errors.New("link target directory changed during resolution") }
			r.directories[len(r.directories)-1].identity = held
			retained, err := checkSnapshotDirectory(child, held)
			if err != nil { return err }
			if retained { return errors.New("link target enters declared recovery subtree") }
		default:
			if len(pending) != 0 { return errors.New("link target traverses a nondirectory") }
		}
	}
	return nil
}
