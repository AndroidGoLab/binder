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

func registerGetIPAddress(s *server.MCPServer) {
	tool := mcp.NewTool("get_ip_address",
		mcp.WithDescription(
			"Get the device IPv4 address(es) of network interfaces, one 'ip addr show' inet line each. "+
				"Returns addresses for all active interfaces.",
		),
		mcp.WithString("interface",
			mcp.Description("Specific interface name (e.g. wlan0, rmnet0). Empty for all."),
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, handleGetIPAddress)
}

func handleGetIPAddress(
	ctx context.Context,
	request mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetIPAddress")
	defer func() { logger.Tracef(ctx, "/handleGetIPAddress") }()

	iface := request.GetString("interface", "")

	var ifIndex uint32
	if iface != "" {
		ifc, err := net.InterfaceByName(iface)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("ip addr: %v", err)), nil
		}
		ifIndex = uint32(ifc.Index)
	}

	addrs, err := listIPv4Addresses(ifIndex)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("ip addr: %v", err)), nil
	}

	lines := make([]string, len(addrs))
	for i, a := range addrs {
		lines[i] = a.String()
	}
	out := strings.TrimSpace(strings.Join(lines, "\n"))

	if out == "" {
		out = "no IP addresses found"
	}

	return mcp.NewToolResultText(out), nil
}
