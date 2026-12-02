//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/electricbubble/gadb"
	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/mark3labs/mcp-go/server"
	"github.com/spf13/cobra"

	"github.com/AndroidGoLab/binder/binder"
	internalOS "github.com/AndroidGoLab/binder/com/android/internal_/os"
	"github.com/AndroidGoLab/binder/interop/gadb/proxy"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// errMissingToolReply indicates that a synchronous MCP transaction returned no distinct reply.
//
// Example: an alias of the request is not a status-bearing reply.
var errMissingToolReply = errors.New("expected a distinct Binder reply")

// recycleToolParcel releases one parcel while preserving the original tool outcome.
//
// Example: a tool with an error return supplies its primary error; a boolean probe logs cleanup failures.
func recycleToolParcel(
	ctx context.Context,
	p *parcel.Parcel,
	operation string,
	role string,
	primary *error,
) {
	binder.ReportParcelRecycleError(ctx, primary, operation, role, p.Recycle())
}

// runRemoteMode serves MCP through a managed or explicitly attached daemon.
//
// Example: serve the same tools with an operator-owned ADB forward.
func runRemoteMode(
	cmd *cobra.Command,
	_ []string,
) (_err error) {
	ctx := cmd.Context()
	logger.Tracef(ctx, "runRemoteMode")
	defer
	// Trace the completed mode and any accumulated shutdown error.
	//
	// Example: correlate the remote mode entry with its exit trace.
	func() { logger.Tracef(ctx, "/runRemoteMode: %v", _err) }()

	connection, err := connectRemote(ctx, cmd)
	if err != nil {
		return err
	}
	defer
	// Preserve the server error when closing its connection or managed session.
	//
	// Example: report both a stdio failure and a failed shutdown.
	func() { _err = errors.Join(_err, connection.Close(ctx)) }()

	sm := newRemoteServiceManager(connection.transport)

	tools := &ToolSet{sm: sm}

	mcpServer := server.NewMCPServer(
		"binder-mcp",
		"1.0.0",
		server.WithToolCapabilities(false),
		server.WithRecovery(),
	)

	tools.Register(mcpServer)
	RegisterShellTools(mcpServer)
	registerRemoteNativeReads(mcpServer, connection.serial, connection.session == nil)
	registerRemoteNativeClear(mcpServer, connection.clearSerial, connection.session == nil)

	logger.Debugf(ctx, "serving MCP over stdio (remote mode)")

	errLogger := log.New(os.Stderr, "binder-mcp: ", log.LstdFlags)

	return server.ServeStdio(mcpServer, server.WithErrorLogger(errLogger))
}

// remoteConnection retains the ownership decision made when connecting.
//
// Example: an attached transport has no managed deployment to dispose.
type remoteConnection struct {
	transport   *proxy.RemoteTransport
	session     *proxy.Session
	serial      string
	clearSerial string
}

// Close releases the managed session or only the attached socket.
//
// Example: reaching MCP EOF leaves an externally owned daemon running.
func (c remoteConnection) Close(ctx context.Context) error {
	if c.session != nil {
		return c.session.Close(ctx)
	}
	return c.transport.Close()
}

// connectRemote selects explicit attachment before considering any managed startup.
//
// Example: a failed handshake to a trusted existing proxy never starts a replacement.
func connectRemote(
	ctx context.Context,
	cmd *cobra.Command,
) (remoteConnection, error) {
	flags := cmd.Flags()
	readSerial, err := attachedNativeReadSerial(flags)
	if err != nil {
		return remoteConnection{}, err
	}
	clearSerial, err := remoteClearSerial(flags, readSerial)
	if err != nil {
		return remoteConnection{}, err
	}
	if flags.Changed("proxy") {
		if flags.Changed("serial") {
			return remoteConnection{}, fmt.Errorf("cannot combine --proxy and --serial")
		}
		address, err := flags.GetString("proxy")
		if err != nil {
			return remoteConnection{}, fmt.Errorf("reading --proxy: %w", err)
		}
		host, port, err := net.SplitHostPort(address)
		number, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || portErr != nil || number == 0 || host == "" || strings.ContainsAny(host, " \t\r\n") {
			return remoteConnection{}, fmt.Errorf("invalid --proxy address %q: expected HOST:PORT", address)
		}
		transport, err := proxy.NewRemoteTransport(address)
		if err != nil {
			return remoteConnection{}, fmt.Errorf("attaching to daemon at %s: %w", address, err)
		}
		return remoteConnection{transport: transport, serial: readSerial, clearSerial: clearSerial}, nil
	}
	serial, err := flags.GetString("serial")
	if err != nil {
		return remoteConnection{}, fmt.Errorf("reading --serial: %w", err)
	}
	if serial == "" {
		serial, err = discoverDeviceSerial()
		if err != nil {
			return remoteConnection{}, fmt.Errorf("auto-discovering device: %w", err)
		}
		logger.Debugf(ctx, "auto-discovered device serial: %s", serial)
	}
	session, err := proxy.NewSession(ctx, serial)
	if err != nil {
		return remoteConnection{}, fmt.Errorf("creating proxy session: %w", err)
	}
	return remoteConnection{transport: session.Transport(), session: session, serial: serial, clearSerial: clearSerial}, nil
}

// discoverDeviceSerial connects to the ADB server and returns the serial
// of the first connected device.
func discoverDeviceSerial() (string, error) {
	client, err := gadb.NewClient()
	if err != nil {
		return "", fmt.Errorf("connecting to ADB server: %w", err)
	}

	devices, err := client.DeviceList()
	if err != nil {
		return "", fmt.Errorf("listing devices: %w", err)
	}

	if len(devices) == 0 {
		return "", fmt.Errorf("no devices connected")
	}

	return devices[0].Serial(), nil
}

// remoteServiceManager implements ServiceLookup by sending binder
// transactions through a RemoteTransport to the device-side daemon.
//
// Descriptor discovery is lazy: CheckService returns a remoteIBinder
// immediately, and the AIDL descriptor is resolved on demand (via the
// well-known map or INTERFACE_TRANSACTION probing). This keeps
// operations like list_services fast.
type remoteServiceManager struct {
	rt *proxy.RemoteTransport

	// descriptorCache maps service name → AIDL descriptor. Populated
	// lazily and shared across all remoteIBinder instances.
	mu              sync.Mutex
	descriptorCache map[servicemanager.ServiceName]string
}

func newRemoteServiceManager(
	rt *proxy.RemoteTransport,
) *remoteServiceManager {
	return &remoteServiceManager{
		rt:              rt,
		descriptorCache: make(map[servicemanager.ServiceName]string),
	}
}

// ListServices returns names from the attached target's service manager.
//
// Example: list registered services without consulting a host method table.
func (rsm *remoteServiceManager) ListServices(
	ctx context.Context,
) (_ []servicemanager.ServiceName, _err error) {
	logger.Tracef(ctx, "remoteServiceManager.ListServices")
	defer
	// Trace the outcome of the service listing.
	//
	// Example: distinguish a failed target query from an empty list.
	func() { logger.Tracef(ctx, "/remoteServiceManager.ListServices: %v", _err) }()

	return rsm.rt.ListServices(ctx)
}

// CheckService returns a lazy Binder endpoint for a name present on the target.
//
// Example: look up a service before querying its interface descriptor.
func (rsm *remoteServiceManager) CheckService(
	ctx context.Context,
	name servicemanager.ServiceName,
) (_ binder.IBinder, _err error) {
	logger.Tracef(ctx, "remoteServiceManager.CheckService(%q)", name)
	defer
	// Trace the outcome of the presence query.
	//
	// Example: distinguish service absence from a discovery failure.
	func() { logger.Tracef(ctx, "/remoteServiceManager.CheckService(%q): %v", name, _err) }()

	// Verify the service is registered via CheckService RPC.
	registered, err := rsm.rt.HasService(ctx, name)
	if err != nil {
		return nil, err
	}

	if !registered {
		return nil, nil
	}

	// Return a lazy IBinder. Descriptor discovery happens on first
	// Transact/ResolveCode call, not here. This keeps bulk operations
	// like list_services (which call CheckService + IsAlive for each
	// service) fast.
	return &remoteIBinder{
		rsm:         rsm,
		serviceName: name,
	}, nil
}

// resolveDescriptor returns the cached AIDL descriptor for a service name,
// or discovers it via the well-known map and INTERFACE_TRANSACTION probing.
func (rsm *remoteServiceManager) resolveDescriptor(
	ctx context.Context,
	name servicemanager.ServiceName,
) (string, error) {
	rsm.mu.Lock()
	defer rsm.mu.Unlock()

	if desc, ok := rsm.descriptorCache[name]; ok {
		return desc, nil
	}

	desc, err := rsm.discoverDescriptor(ctx, name)
	if err != nil {
		return "", err
	}

	rsm.descriptorCache[name] = desc
	return desc, nil
}

// discoverDescriptor finds the AIDL interface descriptor for a named service.
// Uses two strategies:
//  1. Well-known service name → descriptor map (instant).
//  2. INTERFACE_TRANSACTION probing for well-known descriptors only.
//
// Does not try all 1750+ descriptors from the version table — that would
// be prohibitively slow over the network.
func (rsm *remoteServiceManager) discoverDescriptor(
	ctx context.Context,
	name servicemanager.ServiceName,
) (string, error) {
	// Strategy 1: well-known map.
	if desc, ok := wellKnownDescriptors[string(name)]; ok {
		logger.Debugf(ctx, "descriptor for %q: well-known %q", name, desc)
		return desc, nil
	}

	// Strategy 2: probe INTERFACE_TRANSACTION for a subset of likely
	// descriptors. The daemon caches resolved descriptors, so each probe
	// is a single round-trip after the first scan.
	for _, desc := range descriptorGuesses(string(name)) {
		probed, err := probeInterfaceTransaction(ctx, rsm.rt, desc)
		if err != nil {
			continue
		}
		if probed == desc {
			logger.Debugf(ctx, "descriptor for %q: probed %q", name, desc)
			return desc, nil
		}
	}

	return "", fmt.Errorf("cannot discover AIDL descriptor for service %q", name)
}

// probeInterfaceTransaction sends INTERFACE_TRANSACTION to the daemon for
// the given descriptor and returns the descriptor string from the reply.
func probeInterfaceTransaction(
	ctx context.Context,
	rt *proxy.RemoteTransport,
	descriptor string,
) (_ string, _err error) {
	data := parcel.New()
	defer recycleToolParcel(ctx, data, "interface transaction", "request", &_err)

	reply, err := rt.Transact(
		ctx,
		descriptor,
		uint32(binder.InterfaceTransaction),
		0,
		data,
	)
	switch {
	case reply != nil && reply != data:
		defer recycleToolParcel(ctx, reply, "interface transaction", "reply", &_err)
	case err == nil:
		err = errMissingToolReply
	}
	if err != nil {
		return "", err
	}

	return reply.ReadString16()
}

// descriptorGuesses generates a small set of likely AIDL descriptors for a
// service name based on Android naming conventions.
func descriptorGuesses(serviceName string) []string {
	// Common patterns: "foo" → "android.os.IFooManager" etc.
	// Only try a handful of plausible patterns.
	base := strings.ReplaceAll(serviceName, "_", "")
	upper := strings.ToUpper(base[:1]) + base[1:]

	return []string{
		"android.os.I" + upper + "Manager",
		"android.os.I" + upper + "Service",
		"android.os.I" + upper,
		"android.app.I" + upper + "Manager",
		"android.app.I" + upper + "Service",
		"android.app.I" + upper,
	}
}

// wellKnownDescriptors maps Android service names to their AIDL interface
// descriptors. Covers the most commonly used system services.
var wellKnownDescriptors = map[string]string{
	"accessibility":      "android.view.accessibility.IAccessibilityManager",
	"account":            "android.accounts.IAccountManager",
	"activity":           "android.app.IActivityManager",
	"activity_task":      "android.app.IActivityTaskManager",
	"alarm":              "android.app.IAlarmManager",
	"appops":             "android.app.IAppOpsService",
	"audio":              "android.media.IAudioService",
	"autofill":           "android.view.autofill.IAutoFillManager",
	"battery":            "android.os.IBatteryPropertiesRegistrar",
	"batterystats":       "com.android.internal.app.IBatteryStats",
	"bluetooth_manager":  "android.bluetooth.IBluetoothManager",
	"camera":             "android.hardware.ICameraService",
	"clipboard":          "android.content.IClipboard",
	"connectivity":       "android.net.IConnectivityManager",
	"content":            "android.content.IContentService",
	"device_policy":      "android.app.admin.IDevicePolicyManager",
	"display":            "android.hardware.display.IDisplayManager",
	"dreams":             "android.service.dreams.IDreamManager",
	"dropbox":            internalOS.DescriptorIDropBoxManagerService,
	"input":              "android.hardware.input.IInputManager",
	"input_method":       "com.android.internal.view.IInputMethodManager",
	"iphonesubinfo":      "com.android.internal.telephony.IPhoneSubInfo",
	"isms":               "com.android.internal.telephony.ISms",
	"jobscheduler":       "android.app.job.IJobScheduler",
	"location":           "android.location.ILocationManager",
	"media.audio_policy": "android.media.IAudioPolicyService",
	"media.camera":       "android.hardware.ICameraService",
	"media_session":      "android.media.session.ISessionManager",
	"mount":              "android.os.storage.IStorageManager",
	"netd":               "android.os.INetworkManagementService",
	"network_management": "android.os.INetworkManagementService",
	"notification":       "android.app.INotificationManager",
	"package":            "android.content.pm.IPackageManager",
	"permission":         "android.os.IPermissionController",
	"phone":              "com.android.internal.telephony.ITelephony",
	"power":              "android.os.IPowerManager",
	"role":               "android.app.role.IRoleManager",
	"sensorservice":      "android.gui.ISensorServer",
	"statusbar":          "com.android.internal.statusbar.IStatusBarService",
	"telecom":            "com.android.internal.telecom.ITelecomService",
	"telephony.registry": "com.android.internal.telephony.ITelephonyRegistry",
	"uimode":             "android.app.IUiModeManager",
	"usb":                "android.hardware.usb.IUsbManager",
	"user":               "android.os.IUserManager",
	"vibrator":           "android.os.IVibratorService",
	"vibrator_manager":   "android.os.IVibratorManagerService",
	"wallpaper":          "android.app.IWallpaperManager",
	"wifi":               "android.net.wifi.IWifiManager",
	"wifip2p":            "android.net.wifi.p2p.IWifiP2pManager",
	"window":             "android.view.IWindowManager",
}

// remoteIBinder implements binder.IBinder by routing all transactions
// through the RemoteTransport using the service's AIDL descriptor.
//
// Descriptor discovery is lazy: the descriptor is resolved on the first
// call to Transact or ResolveCode, not at construction time. IsAlive
// returns true unconditionally since the service was just confirmed
// registered via CheckService.
type remoteIBinder struct {
	rsm         *remoteServiceManager
	serviceName servicemanager.ServiceName

	// descriptor is populated lazily by ensureDescriptor.
	once       sync.Once
	descriptor string
	descErr    error
}

// ensureDescriptor triggers lazy descriptor resolution.
func (b *remoteIBinder) ensureDescriptor(ctx context.Context) error {
	b.once.Do(func() {
		b.descriptor, b.descErr = b.rsm.resolveDescriptor(ctx, b.serviceName)
	})
	return b.descErr
}

func (b *remoteIBinder) Transact(
	ctx context.Context,
	code binder.TransactionCode,
	flags binder.TransactionFlags,
	data *parcel.Parcel,
) (_ *parcel.Parcel, _err error) {
	logger.Tracef(ctx, "remoteIBinder.Transact(svc=%s, code=%d)", b.serviceName, code)
	defer func() { logger.Tracef(ctx, "/remoteIBinder.Transact: %v", _err) }()

	// For regular AIDL calls the parcel starts with an interface token
	// containing the descriptor. Use it when available — it may differ
	// from the service's own descriptor (e.g., querying a sub-interface).
	if token := peekInterfaceToken(data); token != "" {
		return b.rsm.rt.Transact(ctx, token, uint32(code), uint32(flags), data)
	}

	// Meta-transactions (PING, INTERFACE_TRANSACTION) carry no token.
	// Resolve the service's descriptor to route through the daemon.
	if err := b.ensureDescriptor(ctx); err != nil {
		return nil, fmt.Errorf("resolving descriptor for %q: %w", b.serviceName, err)
	}

	return b.rsm.rt.Transact(ctx, b.descriptor, uint32(code), uint32(flags), data)
}

// ResolveCode returns the daemon's target-side code for the method.
//
// Example: identify a missing target descriptor so stable AIDL can use its compiled code.
func (b *remoteIBinder) ResolveCode(
	ctx context.Context,
	descriptor string,
	method string,
) (binder.TransactionCode, error) {
	metadata, err := b.rsm.rt.ResolveMethod(ctx, binder.Descriptor(descriptor), binder.MethodName(method))
	return metadata.Code, err
}

// ResolveMethod uses metadata from the daemon target without a local transport.
//
// Example: select a target-specific generated request layout on the MCP host.
func (b *remoteIBinder) ResolveMethod(
	ctx context.Context,
	descriptor binder.Descriptor,
	method binder.MethodName,
) (binder.MethodMetadata, error) {
	return b.rsm.rt.ResolveMethod(ctx, descriptor, method)
}

func (b *remoteIBinder) Handle() uint32 {
	return 0
}

// IsAlive returns true unconditionally. The service was confirmed
// registered by CheckService immediately before this IBinder was created.
// Sending a PING through the daemon would require the descriptor, which
// triggers lazy discovery — too expensive for bulk liveness checks.
func (b *remoteIBinder) IsAlive(_ context.Context) bool {
	return true
}

func (b *remoteIBinder) LinkToDeath(_ context.Context, _ binder.DeathRecipient) error {
	return fmt.Errorf("remote: LinkToDeath not supported")
}

func (b *remoteIBinder) UnlinkToDeath(_ context.Context, _ binder.DeathRecipient) error {
	return fmt.Errorf("remote: UnlinkToDeath not supported")
}

func (b *remoteIBinder) Cookie() uintptr {
	return 0
}

func (b *remoteIBinder) Transport() binder.VersionAwareTransport {
	return nil
}

// ProtocolCapabilities returns the daemon's negotiated target snapshot.
//
// Example: generated serializers can inspect the remote endpoint directly.
func (b *remoteIBinder) ProtocolCapabilities() binder.ProtocolCapabilities {
	return b.rsm.rt.ProtocolCapabilities()
}

func (b *remoteIBinder) Identity() binder.CallerIdentity {
	return binder.DefaultCallerIdentity()
}

var _ binder.IBinder = (*remoteIBinder)(nil)

// peekInterfaceToken extracts the AIDL descriptor from a parcel's
// interface token without consuming the parcel data. Returns "" if
// the parcel is too short or the token cannot be read.
//
// Interface token layout (all little-endian):
//
//	offset 0:  int32 strict-mode policy
//	offset 4:  int32 work-source UID
//	offset 8:  int32 vendor header
//	offset 12: int32 char count (UTF-16 characters, excluding null terminator)
//	offset 16: UTF-16LE encoded string
func peekInterfaceToken(p *parcel.Parcel) string {
	if p == nil {
		return ""
	}

	raw := p.Data()

	// 4 int32 header fields = 16 bytes minimum.
	if len(raw) < 16 {
		return ""
	}

	charCount := int32(binary.LittleEndian.Uint32(raw[12:16]))
	if charCount <= 0 || charCount > 1024 {
		return ""
	}

	// UTF-16LE: (charCount + 1) * 2 bytes (+1 for null terminator).
	strBytes := int(charCount+1) * 2
	if len(raw) < 16+strBytes {
		return ""
	}

	units := make([]uint16, charCount)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[16+i*2:])
	}

	return string(utf16.Decode(units))
}
