//go:build linux

package main

import (
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/spf13/cobra"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/servicemanager"
)

const (
	defaultBinderDevice = "/dev/binder"
	defaultMapSize      = 128 * 1024
)

// runDevice opens Binder and serves the on-device MCP tool set over stdio.
//
// Example: local logcat uses the device reader and the command's configured logger.
func runDevice(
	cmd *cobra.Command,
	_ []string,
) error {
	ctx := cmd.Context()

	mapSize, err := cmd.Flags().GetInt("map-size")
	if err != nil {
		return fmt.Errorf("reading --map-size: %w", err)
	}

	targetAPI, err := cmd.Flags().GetInt("target-api")
	if err != nil {
		return fmt.Errorf("reading --target-api: %w", err)
	}

	// Detect the API level from files (versionaware reads
	// /etc/build_flags.json); no child process is forked.
	if targetAPI <= 0 {
		targetAPI = versionaware.DetectAPILevel()
	}

	logger.Debugf(ctx, "opening binder driver (mapSize=%d, targetAPI=%d)", mapSize, targetAPI)

	driver, err := kernelbinder.Open(ctx, binder.WithMapSize(uint32(mapSize)))
	if err != nil {
		return fmt.Errorf("opening binder driver: %w", err)
	}
	defer driver.Close(ctx)

	transport, err := versionaware.NewTransport(ctx, driver, targetAPI)
	if err != nil {
		return fmt.Errorf("initializing version-aware transport: %w", err)
	}

	sm := servicemanager.New(transport)

	tools := &ToolSet{
		sm: sm,
	}

	mcpServer := newNativeMCPServer()

	tools.Register(mcpServer)
	RegisterShellTools(mcpServer)
	registerGetLogcat(mcpServer, " Reads this device.", localLogcatReader{})
	registerListDirectory(mcpServer, " Reads this device.", handleListDirectory)
	registerClearLogcat(mcpServer, " Clears this device.", handleClearLogcat)

	logger.Debugf(ctx, "serving MCP over stdio")

	return serveNativeMCPStdio(ctx, mcpServer)
}
