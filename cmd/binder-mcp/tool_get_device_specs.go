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

// DeviceSpecs holds key device identification and version information.
type DeviceSpecs struct {
	Model         string `json:"model"`
	Manufacturer  string `json:"manufacturer"`
	Brand         string `json:"brand"`
	Device        string `json:"device"`
	Product       string `json:"product"`
	SDKVersion    string `json:"sdk_version"`
	Release       string `json:"android_version"`
	BuildID       string `json:"build_id"`
	Fingerprint   string `json:"fingerprint"`
	Hardware      string `json:"hardware"`
	ABIs          string `json:"supported_abis"`
	SecurityPatch string `json:"security_patch"`
	Serial        string `json:"serial"`
}

func registerGetDeviceSpecs(s *server.MCPServer) {
	tool := mcp.NewTool("get_device_specs",
		mcp.WithDescription(
			"Get structured device specifications: model, manufacturer, "+
				"SDK version, Android version, build ID, hardware, ABIs, etc.",
		),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(true),
	)

	s.AddTool(tool, handleGetDeviceSpecs)
}

func handleGetDeviceSpecs(
	ctx context.Context,
	_ mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	logger.Tracef(ctx, "handleGetDeviceSpecs")
	defer func() { logger.Tracef(ctx, "/handleGetDeviceSpecs") }()

	values, err := getprops(
		"ro.build.model",
		"ro.product.manufacturer",
		"ro.product.brand",
		"ro.product.device",
		"ro.product.name",
		"ro.build.version.sdk",
		"ro.build.version.release",
		"ro.build.display.id",
		"ro.build.fingerprint",
		"ro.hardware",
		"ro.product.cpu.abilist",
		"ro.build.version.security_patch",
		"ro.serialno",
	)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("device specs: %v", err)), nil
	}

	specs := DeviceSpecs{
		Model:         values[0],
		Manufacturer:  values[1],
		Brand:         values[2],
		Device:        values[3],
		Product:       values[4],
		SDKVersion:    values[5],
		Release:       values[6],
		BuildID:       values[7],
		Fingerprint:   values[8],
		Hardware:      values[9],
		ABIs:          values[10],
		SecurityPatch: values[11],
		Serial:        values[12],
	}

	data, err := json.Marshal(specs)
	if err != nil {
		return nil, fmt.Errorf("marshaling device specs: %w", err)
	}

	return mcp.NewToolResultText(string(data)), nil
}
