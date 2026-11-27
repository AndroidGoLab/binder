//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/AndroidGoLab/binder/settings"
)

// AirplaneModeResult holds the airplane mode state.
type AirplaneModeResult struct {
	Enabled bool `json:"enabled"`
}

func (ts *ToolSet) registerGetAirplaneMode(s *server.MCPServer) {
	tool := mcp.NewTool("get_airplane_mode",
		mcp.WithDescription(
			"Check if airplane mode is currently enabled "+
				"(global setting airplane_mode_on, read over binder).",
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, ts.handleGetAirplaneMode)
}

func (ts *ToolSet) handleGetAirplaneMode(
	ctx context.Context,
	_ mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetAirplaneMode")
	defer func() { logger.Tracef(ctx, "/handleGetAirplaneMode") }()

	value, _, err := ts.getSetting(ctx, settings.TableGlobal, "airplane_mode_on")
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("reading airplane_mode_on: %v", err)), nil
	}

	data, err := json.Marshal(AirplaneModeResult{Enabled: value == "1"})
	if err != nil {
		return nil, fmt.Errorf("marshaling airplane mode: %w", err)
	}

	return mcp.NewToolResultText(string(data)), nil
}
