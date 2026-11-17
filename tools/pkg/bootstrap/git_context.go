package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// metadataLine removes exactly the protocol's final newline, not path bytes.
//
// Example: a selected index filename ending in newline retains that newline.
func metadataLine(output []byte) (string, error) {
	if len(output) == 0 || output[len(output)-1] != '\n' { return "", errors.New("unterminated Git metadata response") }
	value := string(output[:len(output)-1])
	if strings.IndexByte(value, 0) >= 0 { return "", errors.New("NUL in Git metadata path") }
	return value, nil
}

// queryGitContext invokes trusted selected Git with unchanged repository env.
// It is metadata execution, not a confinement boundary. The caller must already
// establish effect custody and hold the repository selection metadata stable.
//
// Example: GIT_INDEX_FILE and GIT_COMMON_DIR select their actual caller paths.
func queryGitContext(
	ctx context.Context,
	selectedGit string,
	cwd string,
	environment []string,
	args ...string,
) (string, error) {
	command := exec.CommandContext(ctx, selectedGit, append([]string{"rev-parse"}, args...)...)
	command.Dir = cwd
	command.Env = environment
	data, err := command.Output()
	if err != nil { return "", fmt.Errorf("querying effective Git context: %w", err) }
	return metadataLine(data)
}

// DiscoverGitContext resolves actual caller-selected Git metadata paths.
// Each path uses its own protocol response so embedded newlines cannot confuse
// record boundaries. Source/index/object holds and trusted process effects are
// external preconditions; this query does not acquire them or create authority.
//
// Example: a linked worktree and custom selected index need not share a directory.
func DiscoverGitContext(
	ctx context.Context,
	selectedGit string,
	physicalCWD string,
	environment []string,
) (OriginalGitContext, error) {
	var result OriginalGitContext
	gitDir, err := queryGitContext(ctx, selectedGit, physicalCWD, environment, "--path-format=absolute", "--git-dir")
	if err != nil { return result, err }
	commonDir, err := queryGitContext(ctx, selectedGit, physicalCWD, environment, "--path-format=absolute", "--git-common-dir")
	if err != nil { return result, err }
	index, err := queryGitContext(ctx, selectedGit, physicalCWD, environment, "--path-format=absolute", "--git-path", "index")
	if err != nil { return result, err }
	workTree, err := queryGitContext(ctx, selectedGit, physicalCWD, environment, "--path-format=absolute", "--show-toplevel")
	if err != nil { return result, err }
	prefix, err := queryGitContext(ctx, selectedGit, physicalCWD, environment, "--show-prefix")
	if err != nil { return result, err }
	format, err := queryGitContext(ctx, selectedGit, physicalCWD, environment, "--show-object-format=storage")
	if err != nil { return result, err }
	if !filepath.IsAbs(gitDir) || !filepath.IsAbs(commonDir) || !filepath.IsAbs(index) || !filepath.IsAbs(workTree) { return result, errors.New("effective Git context is not absolute") }
	if _, err := indexDigest(nil, format); err != nil { return result, err }
	return OriginalGitContext{GitDir: []byte(gitDir), CommonDir: []byte(commonDir), IndexPath: []byte(index), WorkTreeRoot: []byte(workTree), Prefix: []byte(prefix), ObjectFormat: format}, nil
}
