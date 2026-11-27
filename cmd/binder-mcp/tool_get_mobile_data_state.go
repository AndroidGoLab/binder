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

// MobileDataResult holds the mobile data state.
type MobileDataResult struct {
	Enabled bool `json:"enabled"`
	// Raw is the setting's value; "null" when it is unset.
	Raw string `json:"raw"`
}

func (ts *ToolSet) registerGetMobileDataState(s *server.MCPServer) {
	tool := mcp.NewTool("get_mobile_data_state",
		mcp.WithDescription(
			"Get the current mobile data enabled/disabled status "+
				"(global setting mobile_data, read over binder).",
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, ts.handleGetMobileDataState)
}

func (ts *ToolSet) handleGetMobileDataState(
	ctx context.Context,
	_ mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetMobileDataState")
	defer func() { logger.Tracef(ctx, "/handleGetMobileDataState") }()

	value, ok, err := ts.getSetting(ctx, settings.TableGlobal, "mobile_data")
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("reading mobile_data: %v", err)), nil
	}
	if !ok {
		value = settingUnsetText
	}

	data, err := json.Marshal(MobileDataResult{Enabled: value == "1", Raw: value})
	if err != nil {
		return nil, fmt.Errorf("marshaling mobile data state: %w", err)
	}

	return mcp.NewToolResultText(string(data)), nil
}
