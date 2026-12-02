package runner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/electricbubble/gadb"
	"github.com/facebookincubator/go-belt/tool/logger"
)

const (
	// localADBHost names the local ADB server before its loopback address is pinned.
	//
	// Example: managed mode admits both IPv4 and IPv6 loopback.
	localADBHost = "localhost"
	// LocalADBPort is the standard port of the managed ADB server.
	//
	// Example: forward discovery and managed native children use the same port.
	LocalADBPort = gadb.AdbServerPort
)

// NewLocalADBClient connects to the local ADB endpoint used by managed devices.
//
// Example: the device runner and forward lookup share the same local server.
func NewLocalADBClient() (gadb.Client, error) {
	client, _, err := connectLocalADB(context.Background())
	return client, err
}

// connectLocalADB resolves only the configured local server and pins its reachable numeric address.
//
// Example: later device operations cannot resolve localhost again to a different server.
func connectLocalADB(ctx context.Context) (gadb.Client, netip.AddrPort, error) {
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", localADBHost)
	if err != nil {
		return gadb.Client{}, netip.AddrPort{}, fmt.Errorf("resolving local ADB server: %w", err)
	}
	return dialLocalADB(addrs, LocalADBPort)
}

// dialLocalADB selects a reachable loopback address before looking up any device.
//
// Example: an IPv6-only server retains its bracketed socket identity.
func dialLocalADB(
	addrs []netip.Addr,
	port uint16,
) (gadb.Client, netip.AddrPort, error) {
	var errs []error
	for _, addr := range addrs {
		addr = addr.Unmap()
		if !addr.IsLoopback() || addr.Zone() != "" {
			continue
		}
		endpoint := netip.AddrPortFrom(addr, port)
		host := addr.String()
		if addr.Is6() {
			host = "[" + host + "]" // gadb appends the port without bracketing the host.
		}
		client, err := gadb.NewClientWith(host, int(port))
		if err == nil {
			return client, endpoint, nil
		}
		errs = append(errs, fmt.Errorf("dialing ADB at %s: %w", endpoint, err))
	}
	if len(errs) == 0 {
		return gadb.Client{}, netip.AddrPort{}, fmt.Errorf("local ADB server has no numeric loopback address")
	}
	return gadb.Client{}, netip.AddrPort{}, errors.Join(errs...)
}

// DeviceRunner pairs a bound device with the concrete endpoint of its ADB server.
//
// Example: deployment and native operations select the same device without discovery at dispatch.
type DeviceRunner struct {
	device gadb.Device
	native *nativeADBBinding
}

// NewDeviceRunner connects to the local ADB server and selects the specified device.
//
// Example: choose the serial reported by device discovery.
func NewDeviceRunner(
	serial string,
) (*DeviceRunner, error) {
	return SelectDeviceRunner(context.Background(), serial)
}

// SelectDeviceRunner selects a device on one admitted local ADB server.
//
// Example: an omitted serial selects the first listed device for managed deployment.
func SelectDeviceRunner(
	ctx context.Context,
	serial string,
) (*DeviceRunner, error) {
	return selectDeviceRunner(ctx, serial, false)
}

// SelectDeviceRunnerWithNativeADB retains a native binding alongside the selected device.
//
// Example: managed MCP takes custody of the binding for the lifetime of its Binder session.
func SelectDeviceRunnerWithNativeADB(
	ctx context.Context,
	serial string,
) (*DeviceRunner, error) {
	return selectDeviceRunner(ctx, serial, true)
}

// selectDeviceRunner optionally anchors native admission before the device list is read.
//
// Example: a regular deployment runner takes no additional socket ownership.
func selectDeviceRunner(
	ctx context.Context,
	serial string,
	withNativeADB bool,
) (_ *DeviceRunner, _err error) {
	client, endpoint, err := connectLocalADB(ctx)
	if err != nil {
		return nil, fmt.Errorf("connecting to ADB server: %w", err)
	}

	var anchor *net.TCPConn
	var anchorErr error
	if withNativeADB {
		anchor, anchorErr = dialNativeADB(ctx, endpoint)
	}
	defer
	// Release an unclaimed native socket if the device selection fails.
	//
	// Example: requesting a nonexistent device does not keep its server alive.
	func() {
		if anchor != nil {
			_err = errors.Join(_err, anchor.Close())
		}
	}()

	devices, err := client.DeviceList()
	if err != nil {
		return nil, fmt.Errorf("listing devices: %w", err)
	}

	for _, dev := range devices {
		if serial == "" || dev.Serial() == serial {
			dr := &DeviceRunner{device: dev}
			if withNativeADB {
				dr.native = bindNativeADBAnchor(ctx, endpoint, dev, anchor, anchorErr)
				anchor = nil // The binding now owns the socket.
			}
			return dr, nil
		}
	}

	return nil, fmt.Errorf("device %q not found among %d connected device(s)", serial, len(devices))
}

// Device returns the device already bound to this runner's ADB client.
//
// Example: establish a forward without looking up the serial a second time.
func (r *DeviceRunner) Device() gadb.Device { return r.device }

// BorrowMCPNativeRead borrows the fixed MCP stdio read route without exposing its owner.
//
// Example: the caller hosts the registered ManagedNativeMode entrypoint and lends this value to read handlers.
func (r *DeviceRunner) BorrowMCPNativeRead() MCPNativeRead {
	return MCPNativeRead{binding: r.native}
}

// BorrowMCPNativeClear borrows the fixed MCP stdio clear route only for an explicitly matched serial.
//
// Example: an MCP command calls this after its separate clear opt-in check.
func (r *DeviceRunner) BorrowMCPNativeClear(explicitSerial string) (MCPNativeClear, error) {
	if explicitSerial == "" || r.native == nil || explicitSerial != r.native.serial {
		return MCPNativeClear{}, fmt.Errorf("managed clear serial differs from the selected device")
	}
	return MCPNativeClear{clearBinding: r.native}, nil
}

// CloseNativeADB releases only the native continuity socket owned by this runner.
//
// Example: a Session closes its own socket without exposing release to native tool handlers.
func (r *DeviceRunner) CloseNativeADB() error {
	if r.native == nil {
		return nil
	}
	return r.native.close()
}

// PushBinary transfers a local file to remotePath on the device and marks it
// executable (0755).
//
// Example: install a compiled daemon at its executable path before starting it on the device.
func (r *DeviceRunner) PushBinary(
	ctx context.Context,
	localPath string,
	remotePath string,
) (_err error) {
	logger.Tracef(ctx, "PushBinary")
	defer func() { logger.Tracef(ctx, "/PushBinary: %v", _err) }()

	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("opening local file %q: %w", localPath, err)
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat local file %q: %w", localPath, err)
	}

	logger.Debugf(ctx, "pushing %q (%d bytes) to %s:%s", localPath, stat.Size(), r.device.Serial(), remotePath)

	if err := r.device.Push(f, remotePath, stat.ModTime(), os.FileMode(0755)); err != nil {
		return fmt.Errorf("pushing to device: %w", err)
	}

	return nil
}

// Run executes a shell command on the device. It captures combined
// stdout/stderr and parses the exit code by appending "; echo $?" to the
// command. If timeout is positive, the command is wrapped with the shell
// timeout utility.
//
// Example: run the installed daemon's startup script and bound the wait for it.
func (r *DeviceRunner) Run(
	ctx context.Context,
	command string,
	timeout time.Duration,
) (_ *RunResult, _err error) {
	logger.Tracef(ctx, "Run")
	defer func() { logger.Tracef(ctx, "/Run: %v", _err) }()

	shellCmd := command
	if timeout > 0 {
		seconds := int(timeout.Seconds())
		if seconds < 1 {
			seconds = 1
		}
		shellCmd = fmt.Sprintf("timeout %d %s", seconds, shellCmd)
	}

	// Append exit-code probe so we can distinguish success from failure.
	shellCmd = fmt.Sprintf("%s; echo \"\\n$?\"", shellCmd)

	logger.Debugf(ctx, "running on %s: %s", r.device.Serial(), shellCmd)

	start := time.Now()
	output, err := r.device.RunShellCommand(shellCmd)
	elapsed := time.Since(start)

	if err != nil {
		return nil, fmt.Errorf("shell command failed: %w", err)
	}

	stdout, exitCode := parseExitCode(output)

	return &RunResult{
		Stdout:   stdout,
		ExitCode: exitCode,
		Duration: elapsed,
	}, nil
}

// Cleanup removes a file from the device.
func (r *DeviceRunner) Cleanup(
	ctx context.Context,
	remotePath string,
) (_err error) {
	logger.Tracef(ctx, "Cleanup")
	defer func() { logger.Tracef(ctx, "/Cleanup: %v", _err) }()

	_, err := r.device.RunShellCommand("rm", "-f", remotePath)
	if err != nil {
		return fmt.Errorf("removing %q: %w", remotePath, err)
	}

	return nil
}

// parseExitCode splits the combined output produced by "; echo $?" into the
// actual command output and an integer exit code.
func parseExitCode(raw string) (stdout string, exitCode int) {
	raw = strings.TrimRight(raw, "\r\n")
	idx := strings.LastIndex(raw, "\n")
	if idx < 0 {
		// The entire output is just the exit code (no preceding output).
		code, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return raw, -1
		}
		return "", code
	}

	codePart := strings.TrimSpace(raw[idx+1:])
	code, err := strconv.Atoi(codePart)
	if err != nil {
		// Could not parse exit code; return the full output.
		return raw, -1
	}

	return strings.TrimRight(raw[:idx], "\r\n"), code
}
