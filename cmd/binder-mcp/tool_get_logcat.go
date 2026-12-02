//go:build linux

package main

import (
	"context"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// defaultLogcatLines bounds snapshots whose callers omit the line count.
//
// Example: get_logcat without arguments examines at most 100 records.
const defaultLogcatLines = 100

// registerGetLogcat exposes the finite snapshot contract for the specified target.
//
// Example: a selected ADB serial is described rather than implied to be local.
func registerGetLogcat(
	s *server.MCPServer,
	target string,
	handler server.ToolHandlerFunc,
) {
	tool := mcp.NewTool(getLogcatTool,
		mcp.WithDescription(
			"Read a finite snapshot of recent Android log entries. "+
				"The entry limit is applied before the optional exact tag filter. "+
				"Uses target-local ANDROID_LOG_TAGS and the supported ANDROID_PRINTF_LOG subset: "+
				"brief, long, process, raw, tag, thread, threadtime, time; usec, nsec, year, zone, epoch, UTC."+target,
		),
		mcp.WithNumber("lines",
			mcp.Description(fmt.Sprintf("Maximum recent entries to read (default: %d; range: 1–%d)", defaultLogcatLines, logcatMaxEntries)),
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

// handleGetLogcat reads a snapshot using this process's Android log reader.
//
// Example: a valid tag with no entries produces empty successful output.
func handleGetLogcat(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetLogcat")
	// Trace completion of the local request.
	//
	// Example: a failed logdr read still gets a terminal trace.
	defer func() { logger.Tracef(ctx, "/handleGetLogcat") }()

	query, err := parseLogcatArguments(request.GetRawArguments())
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	out, err := readLocalLogcat(ctx, query.Lines, query.Tag)
	return nativeReadToolResult("logcat", out, err), nil
}
