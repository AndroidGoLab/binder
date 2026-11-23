package bootstrap

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// GitObject is verified raw object content from the held original object view.
//
// Example: a tree payload is binary and must not be parsed as newline text.
type GitObject struct {
	Kind string
	Data []byte
}

// GitObjects owns one batch process within an already established effect boundary.
// The outer launcher owns descendant/process-family settlement; Close waits this
// direct process only and must not be misrepresented as whole-family custody.
//
// Example: read many original owner blobs without launching one Git per file.
type GitObjects struct {
	command *exec.Cmd
	input io.WriteCloser
	output *bufio.Reader
	format string
	closed bool
	failed bool
}

// OpenGitObjects starts trusted selected Git with original repository context.
// The caller must already hold original object custody and isolate network,
// helper/FD effects. GIT_NO_LAZY_FETCH prevents ordinary promisor fallback;
// it is not claimed to confine an arbitrary selected wrapper or helper.
//
// Example: the original index is never read again while capturing blobs by OID.
func OpenGitObjects(
	ctx context.Context,
	selectedGit string,
	originalCWD string,
	environment []string,
	format string,
) (*GitObjects, error) {
	if _, err := indexDigest(nil, format); err != nil { return nil, err }
	command := exec.CommandContext(ctx, selectedGit, "cat-file", "--batch")
	command.Dir = originalCWD
	command.Env = append(append([]string(nil), environment...), "GIT_NO_LAZY_FETCH=1")
	input, err := command.StdinPipe()
	if err != nil { return nil, err }
	output, err := command.StdoutPipe()
	if err != nil { return nil, errors.Join(err, input.Close()) }
	if err := command.Start(); err != nil { return nil, errors.Join(err, input.Close(), output.Close()) }
	return &GitObjects{command: command, input: input, output: bufio.NewReader(output), format: format}, nil
}

// Read reads and verifies one object by its exact hexadecimal object ID.
// No HEAD fallback, revision expression, path interpretation or lazy fetch is used.
//
// Example: a missing owner blob returns an error rather than working-tree bytes.
func (g *GitObjects) Read(oid string) (_object GitObject, _err error) {
	defer g.noteReadResult(&_err)
	if g.closed { return GitObject{}, errors.New("closed Git object session") }
	return readGitObject(g.input, g.output, g.format, oid)
}

// readGitObject is the sole framing/hash verifier for legacy and native batches.
// The transport supplies actual stream custody; this parser never chooses a ref.
//
// Example: a caller-supplied OID must match the complete kind/size/content hash.
func readGitObject(input io.Writer, output *bufio.Reader, format, oid string) (GitObject, error) {
	var object GitObject
	width, err := indexDigest(nil, format)
	if err != nil { return object, err }
	if len(oid) != len(width)*2 { return object, errors.New("object ID width differs from captured repository") }
	if _, err := hex.DecodeString(oid); err != nil { return object, err }
	if _, err := io.WriteString(input, oid+"\n"); err != nil { return object, err }
	line, err := output.ReadString('\n')
	if err != nil { return object, err }
	header := strings.Fields(line)
	if len(header) != 3 || header[0] != oid { return object, fmt.Errorf("unavailable or unexpected Git object %s", oid) }
	size, err := strconv.ParseInt(header[2], 10, 64)
	if err != nil || size < 0 || uint64(size) > uint64(^uint(0)>>1) { return object, errors.New("invalid Git object size") }
	object.Kind = header[1]
	object.Data = make([]byte, int(size))
	if _, err := io.ReadFull(output, object.Data); err != nil { return GitObject{}, err }
	terminator, err := output.ReadByte()
	if err != nil { return GitObject{}, err }
	if terminator != '\n' { return GitObject{}, errors.New("invalid Git batch delimiter") }
	var digest hash.Hash
	switch format {
	case "sha1": digest = sha1.New()
	case "sha256": digest = sha256.New()
	default: return GitObject{}, errors.New("unsupported object format")
	}
	// hash.Hash.Write never returns an error; streaming avoids copying the payload.
	_, _ = io.WriteString(digest, object.Kind+" "+strconv.Itoa(len(object.Data))+"\x00")
	_, _ = digest.Write(object.Data)
	if hex.EncodeToString(digest.Sum(nil)) != oid { return GitObject{}, errors.New("hash mismatch for Git object") }
	return object, nil
}

// Close closes the batch input and reaps its direct process exactly once.
// Cancellation is owned by the caller's context and enclosing family boundary.
//
// Example: defer Close immediately after opening an object session.
func (g *GitObjects) Close() error {
	if g.closed { return errors.New("already closed Git object session") }
	g.closed = true
	closeErr := g.input.Close()
	var killErr error
	if g.failed { killErr = g.command.Process.Kill() }
	return errors.Join(closeErr, killErr, g.command.Wait())
}

// noteReadResult marks a desynchronized batch stream for termination on Close.
//
// Example: a malformed object header must not leave a blocked stdout writer.
func (g *GitObjects) noteReadResult(result *error) {
	if *result != nil { g.failed = true }
}
