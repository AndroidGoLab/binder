//go:build linux

package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/AndroidGoLab/binder/binder/shellcommand"
	"github.com/AndroidGoLab/binder/interop/gadb/proxy"
)

// proxyFlag names the binder-proxyd address flag shared by the commands
// that can run through the daemon's process stream.
const proxyFlag = "proxy"

// addProxyFlag defines --proxy on flags.
//
// Example: addProxyFlag(cmd.Flags()) on a command that may run remotely.
func addProxyFlag(flags *pflag.FlagSet) {
	flags.String(proxyFlag, "", "binder-proxyd address (host:port) to run through")
}

// newServiceShellCommandCmd runs a service's shell command on this device,
// or through binder-proxyd with --proxy.
//
// Example: bindercli service shell-command thermalservice override-status 0.
func newServiceShellCommandCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "shell-command <name> [args...]",
		Short: "Run a service's shell command (SHELL_COMMAND_TRANSACTION, as `cmd` does)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			addr, err := cmd.Flags().GetString(proxyFlag)
			if err != nil {
				return err
			}
			if addr != "" {
				return runRemote(cmd, addr, proxy.ProcessRequest{Kind: proxy.ProcessKindShellCommand, Args: args})
			}

			ctx := cmd.Context()
			conn, err := OpenConn(ctx, cmd)
			if err != nil {
				return err
			}
			defer conn.Close(ctx)

			svc, err := conn.GetService(ctx, args[0])
			if err != nil {
				return err
			}
			code, err := shellcommand.Run(ctx, svc, args[1:], shellcommand.Stdio{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
			if err != nil {
				return err
			}
			exitWith(int(code))
			return nil
		},
	}
	addProxyFlag(cmd.Flags())
	// Flags after the service name belong to its shell command.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

// newRemoteCmd groups commands run on a device through binder-proxyd.
//
// Example: bindercli remote --proxy 10.0.0.2:7100 shell id.
func newRemoteCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Run commands on a device through binder-proxyd",
	}
	addProxyFlag(cmd.PersistentFlags())
	_ = cmd.MarkPersistentFlagRequired(proxyFlag)
	cmd.AddCommand(newRemoteShellCmd())
	return cmd
}

// newRemoteShellCmd runs a command, or a shell, as binder-proxyd's user,
// with `adb shell` semantics.
//
// Example: bindercli remote --proxy 10.0.0.2:7100 shell cmd thermalservice reset.
func newRemoteShellCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "shell [command [args...]]",
		Short: "Run a command as binder-proxyd's user; without one, a shell (interactive on a terminal)",
		RunE: func(cmd *cobra.Command, args []string) error {
			addr, err := cmd.Flags().GetString(proxyFlag)
			if err != nil {
				return err
			}
			req := proxy.ProcessRequest{Kind: proxy.ProcessKindExec, Args: args}
			stdinFD := int(os.Stdin.Fd())
			if len(args) > 0 || !term.IsTerminal(stdinFD) {
				return runRemote(cmd, addr, req)
			}

			cols, rows, err := term.GetSize(stdinFD)
			if err != nil {
				return fmt.Errorf("reading terminal size: %w", err)
			}
			req.TTY = &proxy.WindowSize{Rows: uint16(rows), Cols: uint16(cols)}
			state, err := term.MakeRaw(stdinFD)
			if err != nil {
				return fmt.Errorf("entering raw mode: %w", err)
			}
			code, err := proxy.RunProcess(cmd.Context(), addr, req, processStdio())
			if restoreErr := term.Restore(stdinFD, state); restoreErr != nil && err == nil {
				err = fmt.Errorf("restoring terminal: %w", restoreErr)
			}
			if err != nil {
				return err
			}
			exitWith(int(code))
			return nil
		},
	}
	// Flags after the command belong to it: `shell ls -l`.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

// runRemote runs req through the daemon at addr with this process's stdio
// and exits with the remote exit code.
//
// Example: the non-terminal body of the remote-capable commands.
func runRemote(
	cmd *cobra.Command,
	addr string,
	req proxy.ProcessRequest,
) error {
	code, err := proxy.RunProcess(cmd.Context(), addr, req, processStdio())
	if err != nil {
		return err
	}
	exitWith(int(code))
	return nil
}

// processStdio lends this process's standard streams to a remote process.
//
// Example: proxy.RunProcess(ctx, addr, req, processStdio()).
func processStdio() proxy.ProcessStdio {
	return proxy.ProcessStdio{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
}

// exitWith ends the process with a command's nonzero exit code.
//
// Example: exitWith(1) after `false`.
func exitWith(code int) {
	if code != 0 {
		os.Exit(code)
	}
}
