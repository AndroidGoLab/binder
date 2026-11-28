//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/AndroidGoLab/binder/interop/gadb/proxy"
)

// proxyFlag names the binder-proxyd address flag shared by the commands
// that can run through the daemon's command sessions.
const proxyFlag = "proxy"

// exitStatusError carries a remote or shell command's nonzero exit
// status out of RunE; main exits with it without printing an error.
//
// Example: return exitStatusError(1) after `false`.
type exitStatusError int

// Error describes the exit status.
//
// Example: "exit status 3".
func (e exitStatusError) Error() string {
	return fmt.Sprintf("exit status %d", int(e))
}

// exitStatusResult maps a command's exit status to RunE's result: nil
// for 0, otherwise an exitStatusError.
//
// Example: return exitStatusResult(int(code)).
func exitStatusResult(status int) error {
	if status == 0 {
		return nil
	}
	return exitStatusError(status)
}

// addProxyFlag defines --proxy on flags.
//
// Example: addProxyFlag(cmd.Flags()) on a command that may run remotely.
func addProxyFlag(flags *pflag.FlagSet) {
	flags.String(proxyFlag, "", "binder-proxyd address (host:port) to run through")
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
	if err := cmd.MarkPersistentFlagRequired(proxyFlag); err != nil {
		panic(fmt.Errorf("marking --%s required: %w", proxyFlag, err))
	}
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
		RunE:
		// Run the command on pipes, or an interactive shell on a
		// terminal when there is no command and stdin is a terminal.
		//
		// Example: `bindercli remote --proxy A shell` from a terminal.
		func(cmd *cobra.Command, args []string) error {
			addr, err := cmd.Flags().GetString(proxyFlag)
			if err != nil {
				return err
			}
			req := proxy.CommandRequest{Kind: proxy.CommandKindExec, Args: args}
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
			code, err := proxy.RunCommand(cmd.Context(), addr, req, commandStdio())
			if restoreErr := term.Restore(stdinFD, state); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("restoring terminal: %w", restoreErr))
			}
			if err != nil {
				return err
			}
			return exitStatusResult(int(code))
		},
	}
	// Flags after the command belong to it: `shell ls -l`.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

// runRemote runs req through the daemon at addr with this process's stdio
// and returns its exit status as RunE's result.
//
// Example: the non-terminal body of the remote-capable commands.
func runRemote(
	cmd *cobra.Command,
	addr string,
	req proxy.CommandRequest,
) error {
	code, err := proxy.RunCommand(cmd.Context(), addr, req, commandStdio())
	if err != nil {
		return err
	}
	return exitStatusResult(int(code))
}

// commandStdio lends this process's standard streams to a remote command.
//
// Example: proxy.RunCommand(ctx, addr, req, commandStdio()).
func commandStdio() proxy.CommandStdio {
	return proxy.CommandStdio{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
}
