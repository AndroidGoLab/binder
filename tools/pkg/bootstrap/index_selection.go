package bootstrap

import (
	"errors"
	"path/filepath"
	"strings"
)

// AcquireDiscoveredIndex binds native caller index spelling to discovered context.
// GIT_INDEX_FILE remains byte-exact, including relative symlink/.. semantics;
// absent selection uses actual GitDir/index. A wrapper-selected context that
// cannot be reconciled with this selection fails explicitly, never locks a
// guessed index. Re-discovery/retry is not silently performed.
// Raw native environment lookup uses its FIRST matching key. Git-reported index
// aliases are reconciled with the same final-symlink lock algorithm before compare.
//
// Example: a custom selected index alias and linked-worktree directory remain exact.
func AcquireDiscoveredIndex(
	environment []string,
	physicalCWD string,
	git OriginalGitContext,
) (*SelectedIndexLease, error) {
	if !filepath.IsAbs(physicalCWD) || !filepath.IsAbs(string(git.GitDir)) || !filepath.IsAbs(string(git.IndexPath)) { return nil, errors.New("selected Git context must be absolute") }
	selected := string(git.GitDir)+string(filepath.Separator)+"index"
	for _, value := range environment {
		if strings.HasPrefix(value, "GIT_INDEX_FILE=") {
			selected = strings.TrimPrefix(value, "GIT_INDEX_FILE=")
			break
		}
	}
	if selected == "" { return nil, errors.New("empty selected index spelling has no admitted file-lock target") }
	if !filepath.IsAbs(selected) { selected = physicalCWD+string(filepath.Separator)+selected }
	discoveredTarget, err := gitLockTarget(string(git.IndexPath))
	if err != nil { return nil, err }
	lease, err := AcquireSelectedIndex(selected)
	if err != nil { return nil, err }
	if lease.IndexPath() != discoveredTarget { return nil, errors.Join(errors.New("selected Git lock target differs from actual discovered index context"), lease.Close()) }
	return lease, nil
}
