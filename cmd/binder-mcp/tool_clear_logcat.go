//go:build linux

package main

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// registerClearLogcat describes only the explicitly authorized destructive target.
//
// Example: an attached read-only binding never registers clear_logcat.
func registerClearLogcat(
	s *server.MCPServer,
	target string,
	handler server.ToolHandlerFunc,
) {
	tool := mcp.NewTool("clear_logcat",
		mcp.WithDescription(
			"Ask Android to clear default log buffers under the current credentials. "+
				"Reports the daemon's acknowledgement for each buffer; affected UIDs are not reported."+target,
		),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
	)

	s.AddTool(tool, handler)
}

// handleClearLogcat submits the fixed local control request without replay.
//
// Example: arguments are rejected before contacting logd.
func handleClearLogcat(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleClearLogcat")
	// Trace completion whether or not the request is valid.
	//
	// Example: unknown per-buffer outcomes still produce a terminal trace.
	defer func() { logger.Tracef(ctx, "/handleClearLogcat") }()

	if len(request.GetArguments()) != 0 {
		return mcp.NewToolResultError("clear_logcat does not accept arguments"), nil
	}
	return logcatClearToolResult(clearLocalLogcat(ctx, &net.Dialer{})), nil
}

// logcatClearToolResult reports per-buffer status without implying rollback or safe replay.
//
// Example: one acknowledged and one unknown outcome produce an MCP tool error.
func logcatClearToolResult(outcomes []logcatClearOutcome) *mcp.CallToolResult {
	var report strings.Builder
	allAcknowledged := true
	for _, outcome := range outcomes {
		fmt.Fprintf(&report, "%s: %s", outcome.buffer, outcome.status)
		if outcome.err != nil {
			fmt.Fprintf(&report, " (%v)", outcome.err)
		}
		report.WriteByte('\n')
		allAcknowledged = allAcknowledged && outcome.status == logcatClearAcknowledged
	}
	report.WriteString("Acknowledgement applies under current credentials; affected UIDs are not reported.")
	if !allAcknowledged {
		return mcp.NewToolResultError(report.String())
	}
	return mcp.NewToolResultText(report.String())
}
