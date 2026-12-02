//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/AndroidGoLab/binder/android/hardware/display"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// BrightnessResult holds the get_brightness response.
//
// Example: return the default display's brightness as a JSON response.
type BrightnessResult struct {
	Brightness float32 `json:"brightness"`
	Error      string  `json:"error,omitempty"`
}

// registerGetBrightness adds the read-only brightness tool to the server.
//
// Example: expose the default display brightness to a remote MCP client.
func (ts *ToolSet) registerGetBrightness(s *server.MCPServer) {
	tool := mcp.NewTool("get_brightness",
		mcp.WithDescription(
			"Get the current display brightness level (0.0 to 1.0) from "+
				"IDisplayManager.getBrightness().",
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, ts.handleGetBrightness)
}

// handleGetBrightness queries the default display using the target's AIDL layout.
//
// Example: honor a target whose brightness method takes no display argument.
func (ts *ToolSet) handleGetBrightness(
	ctx context.Context,
	_ mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetBrightness")
	defer
	// Trace completion of the brightness tool request.
	//
	// Example: correlate the handler entry and exit when Binder returns an error.
	func() { logger.Tracef(ctx, "/handleGetBrightness") }()

	svc, err := ts.sm.CheckService(ctx, servicemanager.ServiceName("display"))
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("looking up display service: %v", err)), nil
	}
	if svc == nil {
		return mcp.NewToolResultError("display service unavailable"), nil
	}

	brightness, err := display.NewDisplayManagerProxy(svc).GetBrightness(ctx, 0)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("getBrightness: %v", err)), nil
	}

	out, err := json.Marshal(BrightnessResult{Brightness: brightness})
	if err != nil {
		return nil, fmt.Errorf("marshaling brightness: %w", err)
	}

	return mcp.NewToolResultText(string(out)), nil
}
