//go:build linux

package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/AndroidGoLab/binder/settings"
)

func (ts *ToolSet) registerListSettings(s *server.MCPServer) {
	tool := mcp.NewTool("list_settings",
		mcp.WithDescription(
			"List all settings in a given namespace (system, secure, or global) "+
				"over binder, one name=value line each, as 'settings list'.",
		),
		mcp.WithString("namespace",
			mcp.Required(),
			mcp.Description("Settings namespace"),
			mcp.Enum("system", "secure", "global"),
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, ts.handleListSettings)
}

func (ts *ToolSet) handleListSettings(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleListSettings")
	defer func() { logger.Tracef(ctx, "/handleListSettings") }()

	table, err := requireSettingsTable(request)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	var list []settings.Setting
	if err := ts.withSettings(ctx, func(c *settings.Client) error {
		list, err = c.List(ctx, table)
		return err
	}); err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("listing %s settings: %v", table, err)), nil
	}

	return mcp.NewToolResultText(formatSettingsList(list)), nil
}

// formatSettingsList renders settings as `settings list` does: one
// name=value line each, sorted (SettingsService sorts the provider's lines).
func formatSettingsList(list []settings.Setting) string {
	lines := make([]string, len(list))
	for i, s := range list {
		lines[i] = s.Name + "=" + s.Value + "\n"
	}
	slices.Sort(lines)
	return strings.Join(lines, "")
}
