package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/codegen"
)

// indexedGenerated classifies candidate staged blobs using the same Go parser as the worktree.
//
// Example: a deleted working file remains owned when its staged blob has a header.
func indexedGenerated(root string) (_ map[string]codegen.GeneratedProducer, result error) {
	grep := exec.Command("git", "grep", "--cached", "-l", "-z", "-F", codegen.GeneratedMarkerPrefix, "--", "*.go")
	grep.Dir = root
	paths, err := grep.Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, fmt.Errorf("finding indexed generated candidates: %w", err)
		}
	}
	owners := make(map[string]codegen.GeneratedProducer)
	if len(paths) == 0 {
		return owners, nil
	}
	var candidates []string
	for _, path := range strings.Split(strings.TrimSuffix(string(paths), "\x00"), "\x00") {
		if strings.HasPrefix(path, nativeImplsPrefix) {
			continue
		}
		candidates = append(candidates, path)
	}
	if len(candidates) == 0 {
		return owners, nil
	}
	var requests strings.Builder
	for _, path := range candidates {
		requests.WriteByte(':')
		requests.WriteString(path)
		requests.WriteByte(0)
	}
	cmd := exec.Command("git", "cat-file", "--batch", "-z")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(requests.String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	finished := false
	// Stop an incomplete batch before returning its original failure.
	//
	// Example: a malformed staged blob stops the remaining Git batch.
	defer func() {
		if finished {
			return
		}
		killErr := cmd.Process.Kill()
		if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			result = errors.Join(result, killErr)
		}
		if err := cmd.Wait(); err != nil {
			var exit *exec.ExitError
			if killErr != nil || !errors.As(err, &exit) {
				result = errors.Join(result, err)
			}
		}
	}()
	reader := bufio.NewReader(pipe)
	for _, path := range candidates {
		header, err := reader.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("reading indexed blob %s: %w", path, err)
		}
		var object, kind string
		var size int
		if _, err := fmt.Sscanf(header, "%s %s %d", &object, &kind, &size); err != nil || kind != "blob" || size < 0 {
			return nil, fmt.Errorf("invalid indexed blob header for %s: %q", path, header)
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(reader, data); err != nil {
			return nil, fmt.Errorf("reading indexed blob %s: %w", path, err)
		}
		terminator, err := reader.ReadByte()
		if err != nil || terminator != '\n' {
			return nil, fmt.Errorf("invalid indexed blob terminator for %s", path)
		}
		owner, err := codegen.ClassifyGenerated(data)
		if err != nil {
			return nil, fmt.Errorf("classifying indexed %s: %w", path, err)
		}
		if owner != codegen.ProducerNone {
			owners[filepath.FromSlash(path)] = owner
		}
	}
	if err := cmd.Wait(); err != nil {
		finished = true
		return nil, fmt.Errorf("reading indexed blobs: %w: %s", err, stderr.String())
	}
	finished = true
	return owners, nil
}
