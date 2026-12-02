//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	"github.com/AndroidGoLab/binder/interop/gadb/runner"
)

// nativeReadTarget authorizes native reads only; nil means the tools are absent.
//
// Example: a managed read cannot switch to an independently attached device.
type nativeReadTarget interface {
	// Serial names the read target without resolving it again.
	//
	// Example: identify the same admitted serial in errors.
	Serial() string
	// ReadNativeStdio runs solely the fixed read exchange.
	//
	// Example: a read handler cannot select a different helper operation.
	ReadNativeStdio(
		ctx context.Context,
		in io.Reader,
		out io.Writer,
		diagnostic io.Writer,
	) error
	// readDescription identifies the route to MCP clients.
	//
	// Example: an attached read does not imply Binder peer identity.
	readDescription() string
}

// nativeClearTarget authorizes only an independently admitted clear; nil leaves the tool absent.
//
// Example: neither a read borrow nor an attached Binder socket can provide clear authority.
type nativeClearTarget interface {
	// Serial names the target matched by clear admission.
	//
	// Example: after an ambiguous failure, report the exact device, not a new selection.
	Serial() string
	// ClearNativeStdio runs solely the fixed clear exchange and reports whether it started.
	//
	// Example: only pre-start failures are reported as not started.
	ClearNativeStdio(
		ctx context.Context,
		in io.Reader,
		out io.Writer,
		diagnostic io.Writer,
	) (bool, error)
	// clearDescription identifies the admitted clear route to clients.
	//
	// Example: an independently attached target does not imply Binder identity.
	clearDescription() string
}

// managedNativeRead borrows the fixed MCP read on the selected managed transport.
//
// Example: the registered runner helper receives the already-admitted exchange.
type managedNativeRead struct{ runner.MCPNativeRead }

// readDescription describes the managed target binding.
//
// Example: a remote read uses the managed device from session selection.
func (r managedNativeRead) readDescription() string {
	return fmt.Sprintf(" Reads the managed ADB device %q.", r.Serial())
}

// managedNativeClear borrows only the fixed MCP clear after explicit opt-in and device match.
//
// Example: a managed read remains a separate value even on the same device.
type managedNativeClear struct{ runner.MCPNativeClear }

// clearDescription describes the managed clear binding.
//
// Example: MCP names the explicitly selected managed device before callers use the tool.
func (c managedNativeClear) clearDescription() string {
	return fmt.Sprintf(" Clears default buffers on the managed ADB device %q.", c.Serial())
}

// attachedNativeRead names an independently admitted read-only endpoint.
//
// Example: attaching a Binder proxy does not select a native device.
type attachedNativeRead string

// attachedReadRoute returns nil when no independent read device was configured.
//
// Example: an attached Binder-only session exposes no native read tools.
func attachedReadRoute(serial string) nativeReadTarget {
	if serial == "" {
		return nil
	}
	return attachedNativeRead(serial)
}

// Serial returns the literal configured read device.
//
// Example: pass a network-device serial unchanged to the fixed child.
func (r attachedNativeRead) Serial() string { return string(r) }

// readDescription warns that native and Binder targets are independently selected.
//
// Example: users can distinguish attached tools from tools on a managed device.
func (r attachedNativeRead) readDescription() string {
	return fmt.Sprintf(" Reads the independently configured ADB device %q; its identity is not verified against the Binder peer.", r.Serial())
}

// ReadNativeStdio executes the fixed read exchange on the independently selected device.
//
// Example: list_directory uses the read mode, not the clear mode.
func (r attachedNativeRead) ReadNativeStdio(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	diagnostic io.Writer,
) error {
	_, err := runAttachedNativeStdio(ctx, r.Serial(), modeNativeReadStdio, in, out, diagnostic)
	return err
}

// attachedNativeClear names a separately admitted independent clear device.
//
// Example: an independent read serial alone cannot produce this value.
type attachedNativeClear string

// attachedClearRoute returns nil when no independent clear device was explicitly configured.
//
// Example: a read-only attached session never registers a clear handler.
func attachedClearRoute(serial string) nativeClearTarget {
	if serial == "" {
		return nil
	}
	return attachedNativeClear(serial)
}

// Serial returns the literal independently configured clear serial.
//
// Example: post-start errors identify that same device without another lookup.
func (c attachedNativeClear) Serial() string { return string(c) }

// clearDescription warns that the clear device was selected independently of the Binder peer.
//
// Example: tools/list does not imply that the two endpoints share a device.
func (c attachedNativeClear) clearDescription() string {
	return fmt.Sprintf(" Clears default buffers on independently configured ADB device %q, not verified against the Binder peer.", c.Serial())
}

// ClearNativeStdio executes one fixed clear exchange on its separately admitted device.
//
// Example: a missing reply does not trigger a retry or permit another operation.
func (c attachedNativeClear) ClearNativeStdio(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	diagnostic io.Writer,
) (bool, error) {
	return runAttachedNativeStdio(ctx, c.Serial(), modeNativeClearStdio, in, out, diagnostic)
}

// nativeStdioMode names one fixed device-side helper mode.
//
// Example: attached reads select modeNativeReadStdio.
type nativeStdioMode string

// runAttachedNativeStdio supervises exactly one child selected by the operation-specific route.
//
// Example: an independent child's failure neither closes the Binder socket nor starts a replacement.
func runAttachedNativeStdio(
	ctx context.Context,
	serial string,
	mode nativeStdioMode,
	in io.Reader,
	out io.Writer,
	diagnostic io.Writer,
) (bool, error) {
	cmd := exec.CommandContext(ctx, "adb", "-s", serial, "shell", "-T", "-e", "none", "exec", deviceNativeReadPath, "--mode", string(mode))
	cmd.WaitDelay = time.Second
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = diagnostic
	if err := cmd.Start(); err != nil {
		return false, err
	}
	return true, errors.Join(cmd.Wait(), ctx.Err())
}
