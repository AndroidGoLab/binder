//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// registerListDirectory exposes the device directory contract for the specified target.
//
// Example: a remote registration identifies the selected device.
func registerListDirectory(
	s *server.MCPServer,
	target string,
	handler server.ToolHandlerFunc,
) {
	tool := mcp.NewTool("list_directory",
		mcp.WithDescription(
			"List a device directory, including hidden files. "+
				"Returns permissions, numeric owner and group, size, UTC modification time, and name."+target,
		),
		mcp.WithString("path",
			mcp.Required(),
			mcp.Description("Directory path on device"),
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, handler)
}

// handleListDirectory reads this process's filesystem without starting a shell.
//
// Example: a missing literal path is returned as an MCP tool error.
func handleListDirectory(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleListDirectory")
	// Trace completion even when the path cannot be read.
	//
	// Example: an ENOENT result still ends the trace.
	defer func() { logger.Tracef(ctx, "/handleListDirectory") }()

	path, err := request.RequireString("path")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	out, err := listDirectory(path)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("list directory: %v", err)), nil
	}

	return mcp.NewToolResultText(out), nil
}

// listDirectory reports a literal path and includes the dot entries of a directory.
//
// Example: listDirectory("/data/local/tmp") lists each entry without starting a process.
func listDirectory(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}

	var body strings.Builder
	if !info.IsDir() {
		if _, err := appendDirectoryEntry(&body, path, path, info); err != nil {
			return "", err
		}
		return body.String(), nil
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		return "", err
	}

	var blocks int64
	for _, name := range []string{".", ".."} {
		entryPath := path + "/" + name
		entryInfo, err := os.Lstat(entryPath)
		if err != nil {
			return "", err
		}
		n, err := appendDirectoryEntry(&body, entryPath, name, entryInfo)
		if err != nil {
			return "", err
		}
		blocks += n
	}

	for _, entry := range entries {
		entryInfo, err := entry.Info()
		if err != nil {
			return "", err
		}
		n, err := appendDirectoryEntry(&body, path+"/"+entry.Name(), entry.Name(), entryInfo)
		if err != nil {
			return "", err
		}
		blocks += n
	}
	return fmt.Sprintf("total %d\n%s", blocks, body.String()), nil
}

// appendDirectoryEntry emits long-list metadata for one entry without following symlinks.
//
// Example: a broken link is reported by its own name and target, not as a read error.
func appendDirectoryEntry(
	body *strings.Builder,
	path string,
	name string,
	info os.FileInfo,
) (int64, error) {
	var target string
	if info.Mode()&os.ModeSymlink != 0 {
		var err error
		target, err = os.Readlink(path)
		if err != nil {
			return 0, err
		}
	}

	stat := info.Sys().(*syscall.Stat_t)
	if body.Len() != 0 {
		body.WriteByte('\n')
	}
	fmt.Fprintf(body, "%s %d %d %d %d %s %s",
		listingPermissions(info.Mode()), stat.Nlink, stat.Uid, stat.Gid,
		info.Size(), info.ModTime().UTC().Format(time.DateTime), name)
	if target != "" {
		body.WriteString(" -> ")
		body.WriteString(target)
	}
	return stat.Blocks / 2, nil
}

// listingPermissions renders the conventional long-list type and permission markers.
//
// Example: an executable directory with mode 0750 renders as drwxr-x---.
func listingPermissions(mode os.FileMode) string {
	var entry [10]byte
	entry[0] = '?'
	switch {
	case mode.IsRegular():
		entry[0] = '-'
	case mode.IsDir():
		entry[0] = 'd'
	case mode&os.ModeSymlink != 0:
		entry[0] = 'l'
	case mode&os.ModeNamedPipe != 0:
		entry[0] = 'p'
	case mode&os.ModeSocket != 0:
		entry[0] = 's'
	case mode&os.ModeCharDevice != 0:
		entry[0] = 'c'
	case mode&os.ModeDevice != 0:
		entry[0] = 'b'
	}
	for i := range 9 {
		entry[i+1] = '-'
		if mode&(1<<(8-i)) != 0 {
			entry[i+1] = "rwx"[i%3]
		}
	}
	for i, special := range [3]os.FileMode{os.ModeSetuid, os.ModeSetgid, os.ModeSticky} {
		if mode&special == 0 {
			continue
		}
		x := (i + 1) * 3
		if entry[x] == 'x' {
			entry[x] = "sst"[i]
			continue
		}
		entry[x] = "SST"[i]
	}
	return string(entry[:])
}
