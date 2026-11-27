//go:build linux

package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerGetCPUInfo(s *server.MCPServer) {
	tool := mcp.NewTool("get_cpu_info",
		mcp.WithDescription(
			"Get CPU information including processor model, core count, "+
				"frequencies, and current usage from /proc/cpuinfo and /proc/stat.",
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, handleGetCPUInfo)
}

func handleGetCPUInfo(
	ctx context.Context,
	_ mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetCPUInfo")
	defer func() { logger.Tracef(ctx, "/handleGetCPUInfo") }()

	cpuInfo, err := readHeadLines("/proc/cpuinfo", 30)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("cpu info: %v", err)), nil
	}

	cpuUsage, err := readHeadLines("/proc/stat", 10)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("cpu usage: %v", err)), nil
	}

	out := "=== CPU Info ===\n" + cpuInfo + "=== CPU Usage ===\n" + cpuUsage
	return mcp.NewToolResultText(strings.TrimSpace(out)), nil
}
