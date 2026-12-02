//go:build linux

package main

import (
	"context"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const defaultLogcatLines = 100

func registerGetLogcat(s *server.MCPServer, target string, handler server.ToolHandlerFunc) {
	tool := mcp.NewTool("get_logcat",
		mcp.WithDescription(
			"Read a finite snapshot of recent Android log entries. "+
				"The entry limit is applied before the optional exact tag filter."+target,
		),
		mcp.WithNumber("lines",
			mcp.Description("Maximum recent entries to read (default: 100; range: 1–10000)"),
		),
		mcp.WithString("tag",
			mcp.Description("Filter by log tag (e.g. 'ActivityManager', 'System.err')"),
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, handler)
}

func handleGetLogcat(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetLogcat")
	defer func() { logger.Tracef(ctx, "/handleGetLogcat") }()

	lines := request.GetInt("lines", defaultLogcatLines)
	tag := request.GetString("tag", "")

	out, err := readLocalLogcat(ctx, lines, tag)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("logcat: %v", err)), nil
	}

	return mcp.NewToolResultText(out), nil
}
