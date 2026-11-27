//go:build linux

package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// The file tools run in the binder-mcp process itself: forking `sh`,
// `head`, `rm` or `base64` for each request costs a process per call and
// routes untrusted paths through shell quoting.

// readHeadLines returns at most n leading lines of the file at path,
// including their line terminators: the in-process `head -n`.
//
// Example: readHeadLines("/proc/meminfo", 20).
func readHeadLines(
	path string,
	n int,
) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var buf bytes.Buffer
	r := bufio.NewReader(f)
	for lines := 0; lines < n; {
		chunk, err := r.ReadSlice('\n')
		buf.Write(chunk)
		switch {
		case err == nil:
			lines++
		case errors.Is(err, bufio.ErrBufferFull):
			// The line continues past the buffer.
		case errors.Is(err, io.EOF):
			return buf.String(), nil
		default:
			return "", fmt.Errorf("reading %q: %w", path, err)
		}
	}
	return buf.String(), nil
}

// writeFile writes content to path, truncating the file or, in appendMode,
// appending to it; a missing file is created (the shell's `>` and `>>`).
//
// Example: writeFile("/data/local/tmp/x.txt", "hello", false).
func writeFile(
	path string,
	content string,
	appendMode bool,
) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if appendMode {
		flags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	f, err := os.OpenFile(path, flags, 0o666)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return fmt.Errorf("writing %q: %w", path, err)
	}
	return f.Close()
}

// removeFile unlinks a non-directory path; a missing path is not an error
// (the semantics of `rm -f`, which refuses directories).
//
// Example: removeFile("/data/local/tmp/x.txt").
func removeFile(path string) error {
	err := syscall.Unlink(path)
	switch {
	case err == nil, errors.Is(err, syscall.ENOENT):
		return nil
	default:
		return &os.PathError{Op: "unlink", Path: path, Err: err}
	}
}
