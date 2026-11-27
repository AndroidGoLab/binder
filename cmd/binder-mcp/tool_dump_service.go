//go:build linux

package main

import (
	"context"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/servicemanager"
)

func (ts *ToolSet) registerDumpService(s *server.MCPServer) {
	tool := mcp.NewTool("dump_service",
		mcp.WithDescription(
			"Dump the state of an Android system service over binder "+
				"(DUMP_TRANSACTION, the text 'dumpsys <service>' prints). "+
				"Needs the DUMP permission (shell or root). Common services: "+
				"activity, window, power, battery, wifi, connectivity, meminfo, "+
				"cpuinfo, package, notification, alarm, audio, display, input.",
		),
		mcp.WithString("service",
			mcp.Required(),
			mcp.Description("Service name (e.g. 'activity', 'battery', 'meminfo')"),
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, ts.handleDumpService)
}

func (ts *ToolSet) handleDumpService(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleDumpService")
	defer func() { logger.Tracef(ctx, "/handleDumpService") }()

	service, err := request.RequireString("service")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	svc, err := ts.sm.CheckService(ctx, servicemanager.ServiceName(service))
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("looking up %q: %v", service, err)), nil
	}
	if svc == nil {
		return mcp.NewToolResultError(fmt.Sprintf("service %q not found", service)), nil
	}

	out, err := binder.Dump(ctx, svc, nil)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("dumping %q: %v", service, err)), nil
	}

	return mcp.NewToolResultText(string(out)), nil
}
