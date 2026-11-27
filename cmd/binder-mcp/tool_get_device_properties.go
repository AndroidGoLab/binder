//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerGetDeviceProperties(s *server.MCPServer) {
	tool := mcp.NewTool("get_device_properties",
		mcp.WithDescription(
			"Get all Android system properties (getprop) as a JSON object "+
				"of key-value pairs. Returns properties like ro.build.model, "+
				"ro.build.version.sdk, ro.product.manufacturer, etc.",
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, handleGetDeviceProperties)
}

func handleGetDeviceProperties(
	ctx context.Context,
	_ mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetDeviceProperties")
	defer func() { logger.Tracef(ctx, "/handleGetDeviceProperties") }()

	props, err := allProperties()
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("getprop: %v", err)), nil
	}

	byName := make(map[string]string, len(props))
	for _, p := range props {
		byName[p.Name] = p.Value
	}

	data, err := json.Marshal(byName)
	if err != nil {
		return nil, fmt.Errorf("marshaling properties: %w", err)
	}

	return mcp.NewToolResultText(string(data)), nil
}
