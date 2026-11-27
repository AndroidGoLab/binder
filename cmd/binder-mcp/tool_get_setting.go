//go:build linux

package main

import (
	"context"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/AndroidGoLab/binder/settings"
)

// settingUnsetText is what `settings get` prints for an unset setting; the
// settings tools keep that output.
const settingUnsetText = "null"

func (ts *ToolSet) registerGetSetting(s *server.MCPServer) {
	tool := mcp.NewTool("get_setting",
		mcp.WithDescription(
			"Read an Android system setting over binder (as 'settings get'; "+
				"prints null when unset). Namespaces: system, secure, global.",
		),
		mcp.WithString("namespace",
			mcp.Required(),
			mcp.Description("Settings namespace"),
			mcp.Enum("system", "secure", "global"),
		),
		mcp.WithString("key",
			mcp.Required(),
			mcp.Description("Setting key name (e.g. screen_brightness, font_scale)"),
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, ts.handleGetSetting)
}

func (ts *ToolSet) handleGetSetting(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetSetting")
	defer func() { logger.Tracef(ctx, "/handleGetSetting") }()

	table, err := requireSettingsTable(request)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	key, err := request.RequireString("key")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	value, ok, err := ts.getSetting(ctx, table, key)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("reading %s/%s: %v", table, key, err)), nil
	}
	if !ok {
		value = settingUnsetText
	}

	return mcp.NewToolResultText(value), nil
}

// requireSettingsTable returns the request's "namespace" argument as a
// settings table, rejecting names outside system, secure and global.
func requireSettingsTable(request mcp.CallToolRequest) (settings.Table, error) {
	namespace, err := request.RequireString("namespace")
	if err != nil {
		return "", err
	}
	switch table := settings.Table(namespace); table {
	case settings.TableSystem, settings.TableSecure, settings.TableGlobal:
		return table, nil
	default:
		return "", fmt.Errorf("unknown settings namespace %q", namespace)
	}
}
