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

// logcatReader reads one already validated snapshot request.
//
// Example: local and selected-device readers share the same MCP argument conversion.
type logcatReader interface {
	// readLogcat returns text and the terminal read error, if any.
	//
	// Example: a tag miss is an empty success.
	readLogcat(
		ctx context.Context,
		query nativeLogcatRequest,
	) (string, error)
}

// registerGetLogcat exposes the finite snapshot contract for the specified target.
//
// Example: a selected ADB serial is described rather than implied to be local.
func registerGetLogcat(
	s *server.MCPServer,
	target string,
	reader logcatReader,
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

	s.AddTool(tool, logcatToolCall{reader: reader}.call)
}

// logcatToolCall translates MCP arguments before contacting its bound reader.
//
// Example: invalid bounds do not open logdr or launch an ADB child.
type logcatToolCall struct {
	reader logcatReader
}

// call admits one MCP snapshot and formats the result.
//
// Example: bounded partial output remains visible alongside a terminal read error.
func (c logcatToolCall) call(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "logcatToolCall.call")
	defer
	// Trace completion for either the local or selected-device request.
	//
	// Example: an argument rejected before dispatch still has a matching exit trace.
	func() { logger.Tracef(ctx, "/logcatToolCall.call") }()

	query, err := parseLogcatArguments(request.GetRawArguments())
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	out, err := c.reader.readLogcat(ctx, query)
	return nativeReadToolResult("logcat", out, err), nil
}

// localLogcatReader reads snapshots from this process's Android log reader.
//
// Example: local MCP reads do not depend on an ADB server.
type localLogcatReader struct{}

// readLogcat reads the requested finite tail with the selected literal tag.
//
// Example: an empty tag uses target-local filtering.
func (localLogcatReader) readLogcat(
	ctx context.Context,
	query nativeLogcatRequest,
) (string, error) {
	return readLocalLogcat(ctx, query.Lines, query.Tag)
}
