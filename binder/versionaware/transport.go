package versionaware

import (
	"context"
	"debug/elf"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/facebookincubator/go-belt/tool/logger"
)

const (
	serviceManagerHandle      = uint32(0)
	serviceManagerDescriptor  = "android.os.IServiceManager"
	activityManagerDescriptor = "android.app.IActivityManager"
)

// frameworkJARDir is the primary directory containing framework JARs
// with AIDL $Stub classes and TRANSACTION_* constants.
const frameworkJARDir = "/system/framework"

// apexMountPrefix is the mount point prefix for APEX modules.
// Starting with Android 10, many framework interfaces (Bluetooth, WiFi,
// Tethering, …) ship as updatable APEX modules whose JARs live outside
// /system/framework/. ResolveMethod scans them before consulting compiled
// tables, which may have stale transaction codes.
//
// SELinux blocks readdir on /apex/ for unprivileged callers, so we
// discover modules by parsing /proc/mounts instead of globbing.
const apexMountPrefix = "/apex/"

// Transport wraps a binder.Transport and adds version-aware
// transaction code resolution via ResolveCode.
//
// All version detection (API level + revision probing) happens
// eagerly in NewTransport. If the device version cannot be
// determined or is unsupported, NewTransport returns an error.
type Transport struct {
	inner                     binder.Transport
	apiLevel                  int
	overrides                 VersionTable
	surfaceComposerCapture    binder.SurfaceComposerCapture
	surfaceComposerDiagnostic string
	androidMethodSources      bool
	cachePath                 string
	sourceDirectories         []string
	supplemental              VersionTable
	sourceMethods             map[string]sourceInterface
	deviceInventoryComplete   bool
	// Revision is the detected AOSP firmware revision (e.g. "36.r4").
	// Set during NewTransport when libbinder.so symbol inspection
	// narrows the candidates to exactly one. Empty if ambiguous.
	Revision Revision
	// mu protects the supplemental declarations and immutable device snapshot publication.
	mu sync.RWMutex
}

// UsesSurfaceComposerAndroid14R35 reports whether the Android 14 r35
// SurfaceComposer contract was selected explicitly or recognized on the device.
//
// Example: a capture client can reject an unknown native wire contract.
func (t *Transport) UsesSurfaceComposerAndroid14R35() bool {
	return t.surfaceComposerCapture == binder.SurfaceComposerCaptureAndroid14R35
}

// CheckSurfaceComposerAndroid14R35 validates the selected native capture contract.
//
// Example: check the device contract before registering a capture listener.
func (t *Transport) CheckSurfaceComposerAndroid14R35() error {
	if t.UsesSurfaceComposerAndroid14R35() {
		return nil
	}
	return fmt.Errorf("versionaware: unsupported SurfaceComposer capture contract on API %d: %s: %s", t.apiLevel, surfaceComposerLibraryPath, t.surfaceComposerDiagnostic)
}

// CheckSurfaceComposerCapture accepts any verified native capture contract.
//
// Example: report the inspected library when the requested capture is unsupported.
func (t *Transport) CheckSurfaceComposerCapture() error {
	if t.surfaceComposerCapture != binder.SurfaceComposerCaptureUnknown {
		return nil
	}
	return fmt.Errorf("versionaware: unsupported SurfaceComposer capture contract on API %d: %s: %s", t.apiLevel, surfaceComposerLibraryPath, t.surfaceComposerDiagnostic)
}

// DetectAPILevel returns the Android API level of the running device.
// Reads /etc/build_flags.json (no fork, no binder dependency).
// Returns 0 if detection fails.
func DetectAPILevel() int {
	return detectAPILevel()
}

// NewTransport creates a version-aware Transport wrapping inner.
//
// targetAPI is the Android API level (e.g., 36). If 0, auto-detects
// from /etc/build_flags.json.
//
// Returns an error if:
//   - the API level cannot be detected (targetAPI==0 and detection fails)
//   - the API level has no compiled version tables
//   - revision probing fails (when multiple revisions exist)
//
// If multiple AOSP revisions exist for the API level, NewTransport
// probes the device via binder transactions to determine which
// revision matches. This requires the binder driver to be open.
func NewTransport(
	ctx context.Context,
	inner binder.Transport,
	targetAPI int,
	opts ...Option,
) (*Transport, error) {
	cfg := Options(opts).config()

	if targetAPI <= 0 {
		targetAPI = detectAPILevel()
	}
	if targetAPI <= 0 {
		return nil, fmt.Errorf("versionaware: unable to detect Android API level; pass --target-api explicitly or ensure /etc/build_flags.json is readable; supported API levels: %v", supportedAPILevels())
	}
	if cfg.SurfaceComposerCapture == binder.SurfaceComposerCaptureAndroid14R35 && targetAPI != surfaceComposerVerifiedAPI {
		return nil, fmt.Errorf("versionaware: Android 14 r35 SurfaceComposer contract requires API %d, got %d", surfaceComposerVerifiedAPI, targetAPI)
	}
	if cfg.SurfaceComposerCapture == binder.SurfaceComposerCaptureUnknown {
		cfg.SurfaceComposerDiagnostic = "no verified contract for this API"
		switch targetAPI {
		case surfaceComposerVerifiedAPI, 36, 37:
			library, err := readSurfaceComposerLibrary(surfaceComposerLibraryPath, targetAPI)
			if profile := library.captureProfile(); err == nil && profile != binder.SurfaceComposerCaptureUnknown {
				cfg.selectSurfaceComposerCapture(profile)
				logger.Debugf(ctx, "versionaware: recognized SurfaceComposer native contract from %s", surfaceComposerLibraryPath)
			} else {
				cfg.SurfaceComposerDiagnostic = fmt.Sprintf("no verified matching contract (ELF class %v, machine %v, build ID %q, inspection error %v)", library.Class, library.Machine, library.BuildID, err)
				logger.Debugf(ctx, "versionaware: SurfaceComposer native contract unrecognized (build ID %q, inspection error %v)", library.BuildID, err)
			}
		}
	}

	// Detect revision from libbinder.so symbols (cheap: single file
	// read, no binder transactions). Done before cache loading so
	// the revision is available for compiled-table lookups.
	var revision Revision
	revisions := filterRevisionsBySOMethodSet(Revisions[targetAPI])
	switch {
	case len(revisions) == 1:
		revision = revisions[0]
		logger.Debugf(ctx, "versionaware: detected revision %s from libbinder.so symbols", revision)
	case len(revisions) > 1:
		// libbinder.so symbols couldn't narrow to one revision.
		// Probe via binder transaction to distinguish candidates.
		probed, err := probeRevision(ctx, inner, targetAPI)
		if err != nil {
			logger.Debugf(ctx, "versionaware: revision probing failed: %v", err)
		} else {
			revision = probed
			logger.Debugf(ctx, "versionaware: detected revision %s from binder probing", revision)
		}
	}

	return &Transport{
		inner:                     inner,
		apiLevel:                  targetAPI,
		overrides:                 cfg.TransactionCodes,
		surfaceComposerCapture:    cfg.SurfaceComposerCapture,
		surfaceComposerDiagnostic: cfg.SurfaceComposerDiagnostic,
		cachePath:                 cfg.CachePath,
		androidMethodSources:      cfg.AndroidMethodSources,
		Revision:                  revision,
	}, nil
}

// MergeTable registers supplemental transaction declarations.
//
// Example: register a known HAL declaration not present among platform sources.
func (t *Transport) MergeTable(extra VersionTable) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.supplemental == nil {
		t.supplemental = VersionTable{}
	}
	for descriptor, methods := range extra {
		if t.supplemental[descriptor] == nil {
			t.supplemental[descriptor] = make(map[string]binder.TransactionCode)
		}
		for method, code := range methods {
			if _, exists := t.supplemental[descriptor][method]; !exists {
				t.supplemental[descriptor][method] = code
			}
		}
	}
}

// ResolveCode projects the transaction code from the canonical method lookup.
//
// Example: obtain a code for a manually marshaled request without bypassing source errors.
func (t *Transport) ResolveCode(
	ctx context.Context,
	descriptor string,
	method string,
) (binder.TransactionCode, error) {
	metadata, err := t.ResolveMethod(ctx, binder.Descriptor(descriptor), binder.MethodName(method))
	return metadata.Code, err
}

// supportedAPILevels returns the list of API levels that have version tables.
func supportedAPILevels() []int {
	levels := make([]int, 0, len(Revisions))
	for level := range Revisions {
		levels = append(levels, level)
	}
	sort.Ints(levels)
	return levels
}

// filterRevisionsBySOMethodSet reads BpServiceManager symbols from
// /system/lib64/libbinder.so to determine which methods exist on
// the device, then filters revision candidates to those whose method
// set matches.
func filterRevisionsBySOMethodSet(revisions []Revision) []Revision {
	deviceMethods := readBpServiceManagerMethods()
	if len(deviceMethods) == 0 {
		return revisions // can't read .so, don't filter
	}

	var filtered []Revision
	for _, rev := range revisions {
		compiled, ok := Tables[rev]
		if !ok {
			continue
		}
		smMethods := compiled.MethodsForDescriptor(serviceManagerDescriptor)
		if smMethods == nil {
			continue
		}
		if methodEntriesMatchDeviceMethods(smMethods, deviceMethods) {
			filtered = append(filtered, rev)
		}
	}

	if len(filtered) == 0 {
		return revisions // no match found, don't filter
	}
	return filtered
}

// methodEntriesMatchDeviceMethods returns true if the compiled table's
// method entries match the methods found in the device's .so.
// A match means: every method in the table exists in the device methods,
// and no device methods are missing from the table.
func methodEntriesMatchDeviceMethods(
	entries []MethodEntry,
	deviceMethods map[string]bool,
) bool {
	// Check that every method in the table exists on the device.
	for _, e := range entries {
		if !deviceMethods[e.Method] {
			return false
		}
	}
	// Check that every device method exists in the table.
	// Build a set from entries for reverse check.
	tableSet := make(map[string]bool, len(entries))
	for _, e := range entries {
		tableSet[e.Method] = true
	}
	for method := range deviceMethods {
		if !tableSet[method] {
			return false
		}
	}
	return true
}

// readBpServiceManagerMethods reads libbinder.so and extracts the
// method names from BpServiceManager symbols.
func readBpServiceManagerMethods() map[string]bool {
	paths := []string{
		"/system/lib64/libbinder.so",
		"/system/lib/libbinder.so",
	}

	for _, path := range paths {
		methods := parseBpMethods(path, "BpServiceManager")
		if len(methods) > 0 {
			return methods
		}
	}
	return nil
}

// parseBpMethods reads an ELF shared library and extracts method names
// from the BpXxx class's exported symbols. Returns a set of method names.
func parseBpMethods(
	path string,
	className string,
) map[string]bool {
	f, err := elf.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	symbols, err := f.DynamicSymbols()
	if err != nil {
		return nil
	}

	// Match demangled C++ symbols like:
	// _ZN7android2os16BpServiceManager10getServiceE...
	// The method name is after the class name length+name prefix.
	prefix := className
	methods := map[string]bool{}

	for _, sym := range symbols {
		if sym.Info&0xf != uint8(elf.STT_FUNC) {
			continue
		}
		name := sym.Name
		// Look for mangled name containing the class name.
		idx := findMangledMethod(name, prefix)
		if idx == "" {
			continue
		}
		methods[idx] = true
	}

	return methods
}

// findMangledMethod extracts the method name from a C++ mangled symbol
// that belongs to the given class. Returns "" if not a match.
// Handles Itanium name mangling: _ZN<len><namespace><len><class><len><method>E...
func findMangledMethod(
	mangled string,
	className string,
) string {
	// Quick filter: must contain the class name.
	classLen := fmt.Sprintf("%d%s", len(className), className)
	idx := strings.Index(mangled, classLen)
	if idx < 0 {
		return ""
	}

	// Skip constructors/destructors (C1, C2, D0, D1, D2).
	rest := mangled[idx+len(classLen):]
	if len(rest) < 2 {
		return ""
	}
	if rest[0] == 'C' || rest[0] == 'D' {
		return ""
	}

	// Parse the method name length + name.
	nameLen := 0
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		nameLen = nameLen*10 + int(rest[i]-'0')
		i++
	}
	if nameLen == 0 || i+nameLen > len(rest) {
		return ""
	}

	// Return the method name as-is from the mangled symbol.
	// AIDL method names may start with uppercase (e.g., "GetApInterfaces",
	// "SendMgmtFrame", "Continue") so we must not force lowercase.
	return rest[i : i+nameLen]
}

// probeRevision determines which revision of the given API level matches
// the running device by calling a distinguishing method on IActivityManager.
//
// Strategy: for each candidate revision, look up the transaction code for
// "isUserAMonkey" on IActivityManager. This method returns a bool (status
// int32 + bool int32 = 8 bytes). If we call the wrong transaction code,
// we either get an error or a different reply size. The first revision
// whose code produces a valid 8-byte reply wins.
func probeRevision(
	ctx context.Context,
	inner binder.Transport,
	apiLevel int,
) (Revision, error) {
	logger.Debugf(ctx, "probing revision for API %d", apiLevel)

	revisions := Revisions[apiLevel]
	if len(revisions) == 0 {
		return "", fmt.Errorf("no revisions for API %d", apiLevel)
	}
	if len(revisions) == 1 {
		return revisions[0], nil
	}

	// Get the activity service handle via raw ServiceManager CheckService.
	activityHandle, err := rawCheckService(ctx, inner, apiLevel, "activity")
	if err != nil {
		return "", fmt.Errorf("cannot look up activity service for probing: %w", err)
	}
	defer func() {
		if releaseErr := inner.ReleaseHandle(ctx, activityHandle); releaseErr != nil {
			logger.Debugf(ctx, "probeRevision: failed to release activity handle %d: %v", activityHandle, releaseErr)
		}
	}()

	// Try each revision's code for isUserAMonkey and check reply size.
	for _, rev := range revisions {
		table := Tables[rev]
		if table == nil {
			continue
		}
		code := table.Resolve(activityManagerDescriptor, "isUserAMonkey")
		if code == 0 {
			continue
		}

		data := parcel.New()
		data.WriteInterfaceToken(activityManagerDescriptor)
		reply, err := inner.Transact(ctx, activityHandle, code, 0, data)
		var replyLen int
		switch {
		case reply != nil && reply != data:
			if err == nil {
				replyLen = reply.Len()
			}
			binder.ReportParcelRecycleError(ctx, &err, "probeRevision", "reply", reply.Recycle())
		case err == nil:
			err = fmt.Errorf("probeRevision: missing or aliased reply")
		}
		binder.ReportParcelRecycleError(ctx, &err, "probeRevision", "request", data.Recycle())
		if err != nil {
			logger.Debugf(ctx, "probeRevision: %s code %d: transact error: %v", rev, code, err)
			continue
		}

		// isUserAMonkey returns: exception code (int32) + bool (int32) = 8 bytes.
		if replyLen == 8 {
			logger.Debugf(ctx, "probeRevision: matched %s (code %d, reply %d bytes)", rev, code, replyLen)
			return rev, nil
		}

		logger.Debugf(ctx, "probeRevision: %s code %d: unexpected reply size %d", rev, code, replyLen)
	}

	return "", fmt.Errorf("no revision matched for API %d across %d candidates; the device firmware may be newer than the compiled AIDL snapshots", apiLevel, len(revisions))
}

// rawCheckService performs a raw ServiceManager CheckService transaction
// to look up a service handle without going through the versionaware layer.
// Tries all distinct checkService codes from the version tables for the
// given API level, since we don't yet know which revision the device runs.
func rawCheckService(
	ctx context.Context,
	inner binder.Transport,
	apiLevel int,
	serviceName string,
) (uint32, error) {
	// Collect distinct checkService codes across revisions for this API level.
	seen := map[binder.TransactionCode]bool{}
	var codes []binder.TransactionCode
	for _, rev := range Revisions[apiLevel] {
		table, ok := Tables[rev]
		if !ok {
			continue
		}
		code := table.Resolve(serviceManagerDescriptor, "checkService")
		if code != 0 && !seen[code] {
			seen[code] = true
			codes = append(codes, code)
		}
	}
	if len(codes) == 0 {
		return 0, fmt.Errorf("cannot determine checkService transaction code for API %d", apiLevel)
	}

	// Try each candidate code. The correct one returns a parseable reply
	// with a binder handle; wrong codes return errors or empty replies.
	for _, code := range codes {
		handle, err := tryCheckService(ctx, inner, code, serviceName)
		if err != nil {
			logger.Debugf(ctx, "rawCheckService: code %d failed: %v", code, err)
			continue
		}
		return handle, nil
	}

	return 0, fmt.Errorf("CheckService(%q): all %d candidate codes failed for API %d", serviceName, len(codes), apiLevel)
}

// tryCheckService attempts a single CheckService transaction at the given code.
func tryCheckService(
	ctx context.Context,
	inner binder.Transport,
	code binder.TransactionCode,
	serviceName string,
) (_ uint32, _err error) {
	data := parcel.New()
	defer
	// Recycle the owned request after the reply.
	//
	// Example: a valid service handle is not discarded on cleanup failure.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "CheckService", "request", data.Recycle())
	}()
	data.WriteInterfaceToken(serviceManagerDescriptor)
	data.WriteString16(serviceName)

	reply, err := inner.Transact(ctx, serviceManagerHandle, code, 0, data)
	if reply != nil && reply != data {
		defer
		// Release the owned reply even when the transport failed.
		//
		// Example: dispose of a rejected candidate before trying its successor.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "CheckService", "reply", reply.Recycle())
		}()
	}
	if err != nil {
		return 0, fmt.Errorf("CheckService(%q): transact: %w", serviceName, err)
	}
	if reply == nil || reply == data {
		return 0, fmt.Errorf("CheckService(%q): missing or aliased reply", serviceName)
	}

	if err := binder.ReadStatus(reply); err != nil {
		return 0, fmt.Errorf("CheckService(%q): status: %w", serviceName, err)
	}

	handle, ok, err := reply.ReadNullableStrongBinder()
	if err != nil {
		return 0, fmt.Errorf("CheckService(%q): reading binder: %w", serviceName, err)
	}
	if !ok {
		return 0, fmt.Errorf("CheckService(%q): service not found", serviceName)
	}

	return handle, nil
}

// DefaultAPILevel, Tables, and Revisions are declared in
// codes_gen.go (with prebuilt_tables tag) or codes_default.go.

// --- Delegate all Transport methods to inner ---

// Transact sends a request through the underlying transport, adapting marked
// interface tokens to the Android 10 wire format when targeting API 29.
//
// Example: send a generated AIDL request to a remote service.
func (t *Transport) Transact(
	ctx context.Context,
	handle uint32,
	code binder.TransactionCode,
	flags binder.TransactionFlags,
	data *parcel.Parcel,
) (_ *parcel.Parcel, _err error) {
	request := data
	if t.apiLevel == binder.APILevelAndroid10 && data != nil {
		request = data.Android10Request()
		if request != data {
			defer
			// Dispose only of the adapter's private clone after the inner call.
			//
			// Example: preserve the caller's original request, including its leases.
			func() {
				binder.ReportParcelRecycleError(ctx, &_err, "versionaware.Transact", "adapted request", request.Recycle())
			}()
		}
	}
	reply, err := t.inner.Transact(ctx, handle, code, flags, request)
	if reply != nil && (reply == data || reply == request) {
		switch {
		case err != nil:
			return nil, err
		case flags&binder.FlagOneway != 0:
			logger.Warnf(ctx, "versionaware.Transact: one-way reply aliases the request (handle %d, code %d)", handle, code)
			return nil, nil
		default:
			return nil, fmt.Errorf("versionaware.Transact: reply aliases the request (handle %d, code %d)", handle, code)
		}
	}
	if reply != nil {
		caps := t.ProtocolCapabilities()
		reply.SetTargetAPILevel(caps.APILevel)
		if reply.DisplayInfoWireProfile() == parcel.DisplayInfoWireProfileUnknown {
			reply.SetDisplayInfoWireProfile(caps.DisplayInfoWireProfile)
		}
		if reply.WireFeatures() == nil {
			reply.SetWireFeatures(caps.WireFeatures)
		}
	}
	return reply, err
}

// UnderlyingBinderTransport returns the wrapped transport for identity checks.
func (t *Transport) UnderlyingBinderTransport() binder.Transport {
	return t.inner
}

func (t *Transport) AcquireHandle(
	ctx context.Context,
	handle uint32,
) error {
	return t.inner.AcquireHandle(ctx, handle)
}

func (t *Transport) ReleaseHandle(
	ctx context.Context,
	handle uint32,
) error {
	return t.inner.ReleaseHandle(ctx, handle)
}

func (t *Transport) RegisterReceiver(
	ctx context.Context,
	receiver binder.TransactionReceiver,
) uintptr {
	return t.inner.RegisterReceiver(ctx, &profiledReceiver{receiver: receiver, transport: t})
}

// RegisterLocalBinder records the owning stub alongside its profiled receiver.
//
// Example: local calls observe the same parcel profile as kernel callbacks.
func (t *Transport) RegisterLocalBinder(ctx context.Context, reg binder.LocalBinderRegistration) uintptr {
	if registry, ok := t.inner.(binder.LocalBinderRegistry); ok {
		reg.Receiver = &profiledReceiver{receiver: reg.Receiver, transport: t}
		return registry.RegisterLocalBinder(ctx, reg)
	}
	return t.RegisterReceiver(ctx, reg.Receiver)
}

// LookupLocalBinder resolves identities only in the underlying driver's namespace.
//
// Example: reject a local node belonging to another Binder device.
func (t *Transport) LookupLocalBinder(identity parcel.LocalBinderIdentity) binder.LocalBinderRegistration {
	if registry, ok := t.inner.(binder.LocalBinderRegistry); ok {
		return registry.LookupLocalBinder(identity)
	}
	return binder.LocalBinderRegistration{}
}

// CanUnregisterReceiver reports whether the underlying transport can remove
// registered receivers.
//
// Example: check cleanup support before registering a callback.
func (t *Transport) CanUnregisterReceiver() bool {
	if capability, ok := t.inner.(binder.ReceiverUnregisterCapability); ok && !capability.CanUnregisterReceiver() {
		return false
	}
	switch t.inner.(type) {
	case binder.ReceiverUnregisterer, binder.ReceiverUnregistererNoError:
		return true
	default:
		return false
	}
}

// UnregisterReceiver removes a previously registered receiver.
//
// Example: release a callback registration after closing its owner.
func (t *Transport) UnregisterReceiver(
	ctx context.Context,
	cookie uintptr,
) error {
	if !t.CanUnregisterReceiver() {
		return fmt.Errorf("versionaware: underlying transport cannot unregister receivers")
	}
	switch unregister := t.inner.(type) {
	case binder.ReceiverUnregisterer:
		return unregister.UnregisterReceiver(ctx, cookie)
	case binder.ReceiverUnregistererNoError:
		unregister.UnregisterReceiver(ctx, cookie)
		return nil
	default:
		return fmt.Errorf("versionaware: underlying transport cannot unregister receivers")
	}
}

func (t *Transport) RequestDeathNotification(
	ctx context.Context,
	handle uint32,
	recipient binder.DeathRecipient,
) error {
	return t.inner.RequestDeathNotification(ctx, handle, recipient)
}

func (t *Transport) ClearDeathNotification(
	ctx context.Context,
	handle uint32,
	recipient binder.DeathRecipient,
) error {
	return t.inner.ClearDeathNotification(ctx, handle, recipient)
}

func (t *Transport) Close(ctx context.Context) error {
	return t.inner.Close(ctx)
}

// APILevel returns the detected Android API level.
func (t *Transport) APILevel() int {
	return t.apiLevel
}

// ProtocolCapabilities returns the connection's target-side protocol facts.
// The capture contract may be automatically recognized or explicitly selected.
//
// Example: choose a capture request format without inferring it from the API.
func (t *Transport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{
		APILevel: t.apiLevel, WireFeatures: DeviceWireFeatures{APILevel: t.apiLevel},
		SurfaceComposerCapture: t.surfaceComposerCapture,
	}
}

// ActiveTable returns a snapshot for transaction-name display, not method resolution.
//
// Example: annotate a known numeric code in CLI output.
func (t *Transport) ActiveTable(ctx context.Context) (VersionTable, error) {
	if _, _, err := t.deviceMethodSource(ctx, ""); err != nil {
		return nil, fmt.Errorf("load device method inventory: %w", err)
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	table := VersionTable{}
	if compiled := Tables[t.Revision]; compiled != nil {
		table = compiled.ToVersionTable()
	}
	for descriptor, source := range t.sourceMethods {
		delete(table, descriptor)
		if source.Conflict != "" {
			continue
		}
		codes := make(map[string]binder.TransactionCode, len(source.Codes))
		for method, code := range source.Codes {
			codes[method] = binder.TransactionCode(code)
		}
		table[descriptor] = codes
	}
	for descriptor, codes := range t.supplemental {
		if _, exists := table[descriptor]; exists {
			continue
		}
		if _, exists := t.sourceMethods[descriptor]; exists {
			continue
		}
		table[descriptor] = maps.Clone(codes)
	}
	for descriptor, codes := range t.overrides {
		if table[descriptor] == nil {
			table[descriptor] = make(map[string]binder.TransactionCode, len(codes))
		}
		maps.Copy(table[descriptor], codes)
	}
	return table, nil
}

// Verify Transport implements binder.VersionAwareTransport.
var _ binder.VersionAwareTransport = (*Transport)(nil)
