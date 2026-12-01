//go:build linux

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

func TestListDirectoryLiteralPath(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.Mkdir("-literal", 0o700))
	require.NoError(t, os.WriteFile("-literal/.hidden", []byte("data"), 0o600))
	require.NoError(t, os.Symlink("not-present", "-literal/dangling"))

	var request mcp.CallToolRequest
	request.Params.Arguments = map[string]any{"path": "-literal"}
	result, err := handleListDirectory(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, result.Content, 1)
	content, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	require.False(t, result.IsError, content.Text)

	lines := strings.Split(content.Text, "\n")
	require.Len(t, lines, 5)
	require.Regexp(t, `^total \d+$`, lines[0])
	require.Regexp(t, `^drwx------ .* \.$`, lines[1])
	require.Regexp(t, `^d......... .* \.\.$`, lines[2])
	require.Regexp(t, `^-rw------- 1 \d+ \d+ 4 .* \.hidden$`, lines[3])
	require.Regexp(t, `^lrwxrwxrwx .* dangling -> not-present$`, lines[4])
}
