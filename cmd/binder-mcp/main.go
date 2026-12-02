//go:build linux

// binder-mcp is an MCP server that exposes Android binder services as
// tools for AI agents. In device mode it runs on-device (agents connect
// via adb shell); in remote mode it runs on the host and proxies binder
// transactions to a device through adb port-forwarding.
package main

import (
	"fmt"
	"os"

	"github.com/facebookincubator/go-belt"
	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/facebookincubator/go-belt/tool/logger/implementation/logrus"
	"github.com/spf13/cobra"

	"github.com/AndroidGoLab/binder/interop/gadb/runner"
)

// Mode selects the operating mode of the MCP server.
type Mode string

const (
	// ModeDevice runs the MCP server on-device, opening /dev/binder directly.
	ModeDevice Mode = "device"

	// ModeRemote runs the MCP server on the host and proxies binder
	// transactions to an Android device via gadb.
	ModeRemote Mode = "remote"
)

func newRootCmd() *cobra.Command {
	logLevel := logger.LevelWarning
	mode := ModeDevice

	cmd := &cobra.Command{
		Use:   "binder-mcp",
		Short: "MCP server exposing Android binder services as AI-agent tools",
		Long: `binder-mcp serves Model Context Protocol (MCP) tools over stdio.

In device mode it opens /dev/binder directly (agents connect via
adb shell /data/local/tmp/binder-mcp). In remote mode it proxies
binder transactions to a device through adb port-forwarding.
Managed remote mode runs get_logcat and list_directory on the selected
device using the current binder-mcp installed at /data/local/tmp/binder-mcp.
With --proxy, the two tools are unavailable unless --native-read-serial
names an independent ADB target. Its identity is not verified against the Binder peer.
Remote clear requires --enable-native-clear with explicit managed --serial,
or a separate --native-clear-serial alongside --proxy.`,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			l := logrus.Default().WithLevel(logLevel)
			ctx := belt.CtxWithBelt(cmd.Context(), belt.New())
			ctx = logger.CtxWithLogger(ctx, l)
			cmd.SetContext(ctx)
			return nil
		},
		RunE:
		// Dispatch one selected mode without mixing remote and fixed stdio options.
		//
		// Example: the managed helper accepts no command or transport selector.
		func(
			cmd *cobra.Command,
			args []string,
		) error {
			if mode != ModeRemote && cmd.Flags().Changed("proxy") {
				return fmt.Errorf("--proxy requires --mode remote")
			}
			if mode != ModeRemote && cmd.Flags().Changed(nativeReadSerialFlag) {
				return fmt.Errorf("--%s requires --mode remote with --proxy", nativeReadSerialFlag)
			}
			if mode != ModeRemote && (cmd.Flags().Changed(enableNativeClearFlag) || cmd.Flags().Changed(nativeClearSerialFlag)) {
				return fmt.Errorf("native clear options require --mode remote")
			}
			switch mode {
			case ModeDevice:
				return runDevice(cmd, args)
			case ModeRemote:
				return runRemoteMode(cmd, args)
			case modeNativeReadStdio:
				return serveNativeReadStdio(cmd.Context(), os.Stdin, os.Stdout)
			case modeNativeClearStdio:
				return serveSelectedLogcatClear(cmd.Context())
			case runner.ManagedNativeMode:
				if len(args) != 0 || cmd.Flags().Changed("serial") {
					return fmt.Errorf("managed native stdio accepts no arguments or serial override")
				}
				return serveManagedNativeStdio(cmd.Context())
			default:
				return fmt.Errorf("unknown mode %q; supported: device, remote", mode)
			}
		},
	}

	cmd.PersistentFlags().Var(
		&logLevel,
		"log-level",
		"log level: trace, debug, info, warning, error, fatal, panic",
	)
	cmd.Flags().StringVar(
		(*string)(&mode),
		"mode",
		string(ModeDevice),
		"operating mode: device (on-device binder) or remote (adb bridge via gadb)",
	)
	cmd.Flags().String(
		"serial",
		"",
		"device serial for remote mode (empty = auto-discover first device)",
	)
	cmd.Flags().String("proxy", "", "attach to a trusted existing daemon at HOST:PORT (remote mode; mutually exclusive with --serial; closes only the connection)")
	cmd.Flags().String(nativeReadSerialFlag, "", "independent ADB device for get_logcat and list_directory with --proxy; not verified against the Binder peer")
	cmd.Flags().Bool(enableNativeClearFlag, false, "enable clear_logcat on the explicitly selected managed --serial")
	cmd.Flags().String(nativeClearSerialFlag, "", "opt in to clear_logcat on this independent ADB device with --proxy; not verified against the Binder peer")
	cmd.Flags().String(
		"binder-device",
		defaultBinderDevice,
		"path to the binder device (device mode)",
	)
	cmd.Flags().Int(
		"map-size",
		defaultMapSize,
		"binder mmap size in bytes (device mode)",
	)
	cmd.Flags().Int(
		"target-api",
		0,
		"Android API level (0 = auto-detect, device mode)",
	)

	return cmd
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
