package versionaware

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware/dex"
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
// /system/framework/. Without scanning these, ResolveCode falls back
// to compiled tables which may have stale transaction codes.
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
	table                     VersionTable
	overrides                 VersionTable
	surfaceComposerCapture    binder.SurfaceComposerCapture
	surfaceComposerDiagnostic string
	version                   string
	cachePath                 string
	sourceDirectories         []string
	supplemental              VersionTable
	sourceMethods             map[string]sourceInterface
	// Revision is the detected AOSP firmware revision (e.g. "36.r4").
	// Set during NewTransport when libbinder.so symbol inspection
	// narrows the candidates to exactly one. Empty if ambiguous.
	Revision Revision
	// signatures maps interface descriptors to their method signatures
	// (parameter type descriptor lists). Populated alongside table
	// during lazy JAR extraction.
	signatures map[string]dex.MethodSignatures
	// signaturesLoaded tracks whether signatures have been extracted
	// from device JARs. Separate from ScannedJARs because the cache
	// stores transaction codes but not signatures — JARs marked as
	// scanned in the cache need re-scanning for signatures.
	signaturesLoaded bool
	// ScannedJARs tracks which framework JARs have been fully scanned
	// for $Stub classes. Keyed by JAR filename (e.g. "framework.jar").
	// Persisted in the cache to avoid re-scanning across runs.
	ScannedJARs map[string]bool
	// mu protects table, signatures, and ScannedJARs from concurrent
	// read+write during lazy descriptor extraction. RLock for reads
	// (ResolveCode/ResolveMethodSignature fast path), Lock for writes
	// (lazyExtractDescriptor). Required because Go maps are not safe
	// for concurrent access.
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

	// Try loading from cache if configured.
	if cfg.CachePath != "" {
		fingerprint := resolvedTableFingerprint(targetAPI, revision)
		cached := loadCachedTable(cfg.CachePath, fingerprint)
		if cached != nil {
			logger.Debugf(ctx, "versionaware: loaded cached transaction codes from %s (%d interfaces, %d scanned JARs)", cfg.CachePath, len(cached.ResolvedTable), len(cached.ScannedJARs))
			scannedJARs := make(map[string]bool, len(cached.ScannedJARs))
			for _, jar := range cached.ScannedJARs {
				scannedJARs[jar] = true
			}
			return &Transport{
				inner:                     inner,
				apiLevel:                  targetAPI,
				table:                     cached.ResolvedTable,
				overrides:                 cfg.TransactionCodes,
				surfaceComposerCapture:    cfg.SurfaceComposerCapture,
				surfaceComposerDiagnostic: cfg.SurfaceComposerDiagnostic,
				version:                   fmt.Sprintf("%d.cached", targetAPI),
				cachePath:                 cfg.CachePath,
				Revision:                  revision,
				signatures:                map[string]dex.MethodSignatures{},
				ScannedJARs:               scannedJARs,
			}, nil
		}
	}

	// If framework JARs are readable, skip upfront extraction entirely.
	// Individual interfaces are extracted on demand by ResolveCode's lazy
	// path: framework interfaces from DEX, HAL interfaces from compiled
	// tables. This avoids the 90ms cold-run cost of scanning all 38 JARs.
	if frameworkJARsAvailable() {
		version := fmt.Sprintf("%d.device", targetAPI)
		logger.Debugf(ctx, "versionaware: framework JARs available; interfaces will be extracted on demand")
		return &Transport{
			inner:                     inner,
			apiLevel:                  targetAPI,
			table:                     VersionTable{},
			overrides:                 cfg.TransactionCodes,
			surfaceComposerCapture:    cfg.SurfaceComposerCapture,
			surfaceComposerDiagnostic: cfg.SurfaceComposerDiagnostic,
			version:                   version,
			cachePath:                 cfg.CachePath,
			Revision:                  revision,
			signatures:                map[string]dex.MethodSignatures{},
			ScannedJARs:               map[string]bool{},
		}, nil
	}

	// Framework JARs not available — resolve a full table from compiled
	// version tables with revision detection.
	table, version, err := resolveTable(ctx, inner, targetAPI)
	if err != nil {
		return nil, err
	}

	// Save to cache if configured.
	if cfg.CachePath != "" {
		fingerprint := resolvedTableFingerprint(targetAPI, revision)
		if saveCachedTable(ctx, cfg.CachePath, fingerprint, table, nil) {
			logger.Debugf(ctx, "versionaware: cached resolved transaction codes to %s", cfg.CachePath)
		} else {
			cfg.CachePath = ""
		}
	}

	return &Transport{
		inner:                     inner,
		apiLevel:                  targetAPI,
		table:                     table,
		overrides:                 cfg.TransactionCodes,
		surfaceComposerCapture:    cfg.SurfaceComposerCapture,
		surfaceComposerDiagnostic: cfg.SurfaceComposerDiagnostic,
		version:                   version,
		cachePath:                 cfg.CachePath,
		Revision:                  revision,
		signatures:                map[string]dex.MethodSignatures{},
		ScannedJARs:               map[string]bool{},
	}, nil
}

// resolveTable builds a version table from compiled AIDL snapshots.
// Used when framework JARs are not available (e.g., non-Android host).
// Determines the correct revision via libbinder.so symbol inspection
// and/or binder transaction probing.
func resolveTable(
	ctx context.Context,
	inner binder.Transport,
	targetAPI int,
) (VersionTable, string, error) {
	logger.Warnf(ctx, "versionaware: framework JARs not available or unreadable at %s; falling back to compiled version tables (transaction codes may be inaccurate)", frameworkJARDir)

	revisions := Revisions[targetAPI]
	if len(revisions) == 0 {
		return nil, "", fmt.Errorf("versionaware: API level %d is not supported and framework JARs not readable; supported API levels: %v", targetAPI, supportedAPILevels())
	}

	// Narrow revision candidates by checking which methods exist in
	// libbinder.so's BpServiceManager. This distinguishes old-style
	// (no getService2/checkService2) from new-style method ordering
	// without any binder transactions.
	revisions = filterRevisionsBySOMethodSet(revisions)

	var version Revision
	switch len(revisions) {
	case 1:
		version = revisions[0]
	default:
		var err error
		version, err = probeRevision(ctx, inner, targetAPI)
		if err != nil {
			return nil, "", fmt.Errorf("versionaware: probing revision for API %d: %w", targetAPI, err)
		}
	}

	compiled, ok := Tables[version]
	if !ok {
		return nil, "", fmt.Errorf("versionaware: no transaction code table for version %q", version)
	}

	table := compiled.ToVersionTable()
	logger.Debugf(ctx, "versionaware: using compiled version table %s (%d interfaces)", version, len(table))
	return table, string(version), nil
}

// resolvedTableFingerprint returns a fingerprint that changes when
// the device's firmware changes, invalidating cached transaction codes.
// Combines API level, detected revision, and framework JAR fingerprint.
func resolvedTableFingerprint(apiLevel int, revision Revision) string {
	fp := frameworkFingerprint()
	return fmt.Sprintf("api=%d;rev=%s;jars=%s", apiLevel, revision, fp)
}

// MergeTable adds entries from extra into the transport's version table.
// Existing entries are not overwritten. This is useful for registering
// stable AIDL HAL interfaces whose transaction codes are not extracted
// from framework JARs.
func (t *Transport) MergeTable(
	extra VersionTable,
) {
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

	for descriptor, methods := range extra {
		if t.table[descriptor] == nil {
			t.table[descriptor] = make(map[string]binder.TransactionCode)
		}
		for method, code := range methods {
			if _, exists := t.table[descriptor][method]; !exists {
				t.table[descriptor][method] = code
			}
		}
	}
}

// ResolveCode resolves an AIDL method name to the correct transaction code
// for the detected device version.
//
// If the descriptor is not in the pre-loaded table, ResolveCode attempts
// on-demand extraction from the device's framework JARs. This handles
// cases where the cache is stale or a new interface is needed that wasn't
// in the initial extraction.
//
// Returns an error if the method is not found in the version table
// (e.g., calling a method that does not exist on the device's API level).
func (t *Transport) ResolveCode(
	ctx context.Context,
	descriptor string,
	method string,
) (binder.TransactionCode, error) {
	if descriptor == surfaceComposerDescriptor && method == "captureDisplayById" &&
		t.surfaceComposerCapture != binder.SurfaceComposerCaptureUnknown &&
		t.surfaceComposerCapture != binder.SurfaceComposerCaptureAndroid14R35 {
		return 0, fmt.Errorf("versionaware: %s.%s requires profile-aware CaptureDisplayByIdSync", descriptor, method)
	}
	if code := t.overrides.Resolve(descriptor, method); code != 0 {
		return code, nil
	}
	// Fast path: descriptor already in table.
	t.mu.RLock()
	code := t.table.Resolve(descriptor, method)
	needsLazy := code == 0 && t.table[descriptor] == nil
	t.mu.RUnlock()

	if code != 0 {
		return code, nil
	}

	// If the entire descriptor is missing (not just the method),
	// try lazy extraction from device JARs.
	if needsLazy {
		code = t.lazyExtractDescriptor(ctx, descriptor, method)
		if code != 0 {
			return code, nil
		}
	}

	// An empty table is the cached negative result: no source on the
	// device defines this descriptor. ErrUnknownDescriptor lets only
	// VintfStability proxies fall back to their compiled AIDL codes.
	t.mu.RLock()
	unknown := len(t.table[descriptor]) == 0
	t.mu.RUnlock()
	if unknown {
		return 0, fmt.Errorf("versionaware: %s in version %s: %w", descriptor, t.version, binder.ErrUnknownDescriptor)
	}
	return 0, fmt.Errorf("versionaware: method %s.%s not found in version %s: %w", descriptor, method, t.version, binder.ErrUnknownMethod)
}

// ResolveMethodSignature returns the parameter type descriptor list
// (DEX format) for the given method on the target device. Returns nil
// if the signature is unknown or cannot be extracted.
//
// The signatures are extracted from the device's framework JARs during
// the same lazy extraction pass used by ResolveCode.
func (t *Transport) ResolveMethodSignature(
	ctx context.Context,
	descriptor string,
	method string,
) []string {
	if t.surfaceComposerCapture != binder.SurfaceComposerCaptureUnknown && descriptor == surfaceComposerDescriptor {
		switch method {
		case "captureDisplayById":
			return []string{"J", "Landroid/gui/CaptureArgs;", "Landroid/gui/IScreenCaptureListener;"}
		case "getPhysicalDisplayIds":
			return []string{}
		}
	}
	// Fast path: check if signatures are already loaded.
	t.mu.RLock()
	loaded := t.signaturesLoaded
	sigs := t.signatures[descriptor]
	t.mu.RUnlock()

	if loaded && sigs != nil {
		return sigs[method]
	}

	if !loaded {
		// Signatures haven't been extracted yet. The cache only stores
		// transaction codes, not signatures, so JARs marked as scanned
		// may need re-scanning for $Stub$Proxy method prototypes.
		t.loadSignatures(ctx)

		t.mu.RLock()
		sigs = t.signatures[descriptor]
		t.mu.RUnlock()

		if sigs != nil {
			return sigs[method]
		}
	}

	// Trigger lazy extraction which may find new JARs.
	t.lazyExtractDescriptor(ctx, descriptor, method)

	t.mu.RLock()
	sigs = t.signatures[descriptor]
	t.mu.RUnlock()

	if sigs != nil {
		return sigs[method]
	}

	return nil
}

// loadSignatures scans all known framework JARs for method signatures,
// regardless of whether they were already scanned for transaction codes.
func (t *Transport) loadSignatures(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.signaturesLoaded {
		return // another goroutine loaded them
	}

	for _, dir := range jarDirectories() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jar") {
				continue
			}
			jarPath := dir + "/" + entry.Name()
			sigs, err := dex.ExtractSignaturesFromJAR(jarPath)
			if err != nil {
				continue
			}
			for iface, ms := range sigs {
				if t.signatures[iface] == nil {
					t.signatures[iface] = ms
				}
			}
		}
	}

	t.signaturesLoaded = true
}

// lazyExtractDescriptor attempts on-demand extraction of a single
// interface descriptor. Uses a two-phase procedure:
//
// Phase 1 scans ALL unscanned JARs in /system/framework/, merging
// every discovered $Stub class into the table. This is done in full
// (no early stop) so that subsequent lookups for other descriptors
// hit the fast path. After scanning, checks if the descriptor is now
// in the table.
//
// Phase 2 falls back to compiled version tables, using t.Revision
// if available for an exact match, otherwise iterating all revisions.
func (t *Transport) lazyExtractDescriptor(
	ctx context.Context,
	descriptor string,
	method string,
) binder.TransactionCode {
	t.mu.Lock()
	defer t.mu.Unlock()

	// Double-check after acquiring write lock: another goroutine may
	// have already extracted this descriptor.
	if code := t.table.Resolve(descriptor, method); code != 0 {
		return code
	}
	if t.table[descriptor] != nil {
		return 0 // descriptor present but method missing — no retry
	}

	modified := false

	// Phase 1: scan all unscanned JARs in /system/framework/ and APEX
	// javalib directories. APEX modules (Bluetooth, WiFi, Tethering, …)
	// ship framework JARs outside /system/framework/ starting with Android 10.
	// Uses ExtractAllFromJAR to extract both transaction codes and method
	// signatures in a single pass over each JAR's DEX data.
	for _, dir := range jarDirectories() {
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jar") {
				continue
			}

			jarPath := dir + "/" + entry.Name()
			if t.ScannedJARs[jarPath] {
				continue
			}

			contents, err := dex.ExtractAllFromJAR(jarPath)
			if err != nil {
				logger.Debugf(ctx, "versionaware: extracting from %s: %v", jarPath, err)
				t.ScannedJARs[jarPath] = true
				modified = true
				continue
			}

			if contents != nil {
				for iface, codes := range contents.Codes {
					if t.table[iface] == nil {
						t.table[iface] = make(map[string]binder.TransactionCode, len(codes))
					}
					for m, c := range codes {
						t.table[iface][m] = binder.TransactionCode(c)
					}
				}
				for iface, sigs := range contents.Signatures {
					t.signatures[iface] = sigs
				}
			}
			t.ScannedJARs[jarPath] = true
			modified = true
		}
	}

	// Check if Phase 1 found the descriptor.
	if code := t.table.Resolve(descriptor, method); code != 0 {
		if modified {
			t.saveCache(ctx)
		}
		return code
	}
	if t.table[descriptor] != nil {
		// Descriptor found but method missing — save and return.
		if modified {
			t.saveCache(ctx)
		}
		return 0
	}

	// Phase 2: fall back to compiled version tables.
	logger.Debugf(ctx, "versionaware: %s not in JARs, trying compiled tables", descriptor)
	codes := t.lookupCompiledDescriptor(descriptor)
	if codes != nil {
		logger.Debugf(ctx, "versionaware: lazy extracted %s from compiled tables (%d methods)", descriptor, len(codes))
		t.table[descriptor] = make(map[string]binder.TransactionCode, len(codes))
		for m, c := range codes {
			t.table[descriptor][m] = binder.TransactionCode(c)
		}
		t.saveCache(ctx)
		return t.table.Resolve(descriptor, method)
	}

	// Not found in any source. Cache negative result so subsequent
	// calls skip the expensive lookup and fall back to the hardcoded
	// transaction code in the generated proxy.
	logger.Debugf(ctx, "versionaware: %s not found in any source", descriptor)
	t.table[descriptor] = make(map[string]binder.TransactionCode)
	if modified {
		t.saveCache(ctx)
	}
	return 0
}

// saveCache persists the current table and scanned JAR list to disk.
// Must be called with t.mu held.
func (t *Transport) saveCache(ctx context.Context) {
	if t.cachePath == "" {
		return
	}
	fingerprint := resolvedTableFingerprint(t.apiLevel, t.Revision)
	scannedJARs := make([]string, 0, len(t.ScannedJARs))
	for jar := range t.ScannedJARs {
		scannedJARs = append(scannedJARs, jar)
	}
	if !saveCachedTable(ctx, t.cachePath, fingerprint, t.table, scannedJARs) {
		t.cachePath = ""
		return
	}
	logger.Debugf(ctx, "versionaware: cache updated (%d interfaces, %d scanned JARs)", len(t.table), len(t.ScannedJARs))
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

// lookupCompiledDescriptor searches compiled version tables for a single
// descriptor. If t.Revision is set, only that revision is checked;
// otherwise all revisions for the API level are tried (first match wins).
// Used as a fallback for interfaces not found in framework JARs
// (e.g., HAL interfaces).
func (t *Transport) lookupCompiledDescriptor(
	descriptor string,
) dex.TransactionCodes {
	// Fast path: exact revision known.
	if t.Revision != "" {
		compiled, ok := Tables[t.Revision]
		if !ok {
			return nil
		}
		methods := compiled.MethodsForDescriptor(descriptor)
		if methods == nil {
			return nil
		}
		codes := make(dex.TransactionCodes, len(methods))
		for _, m := range methods {
			codes[m.Method] = uint32(m.Code)
		}
		return codes
	}

	// Slow path: iterate all revisions for the API level.
	// If the detected API level has no tables, fall back to
	// DefaultAPILevel's tables (the codes were generated from
	// the same AIDL sources as the proxy code).
	for _, level := range []int{t.apiLevel, DefaultAPILevel} {
		for _, rev := range Revisions[level] {
			compiled, ok := Tables[rev]
			if !ok {
				continue
			}
			methods := compiled.MethodsForDescriptor(descriptor)
			if methods == nil {
				continue
			}
			codes := make(dex.TransactionCodes, len(methods))
			for _, m := range methods {
				codes[m.Method] = uint32(m.Code)
			}
			return codes
		}
	}
	return nil
}

// jarDirectories returns all directories that may contain framework JARs:
// /system/framework/ plus javalib/ inside each mounted APEX module.
// APEX modules are discovered from /proc/mounts because SELinux blocks
// readdir on /apex/ for unprivileged processes.
func jarDirectories() []string {
	dirs := []string{frameworkJARDir}

	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return dirs
	}

	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		mountPoint := fields[1]

		// Skip versioned mounts (e.g. /apex/com.android.bt@361099999);
		// prefer the unversioned symlink (/apex/com.android.bt).
		if !strings.HasPrefix(mountPoint, apexMountPrefix) || strings.Contains(mountPoint, "@") {
			continue
		}

		javalibDir := mountPoint + "/javalib"
		if seen[javalibDir] {
			continue
		}
		seen[javalibDir] = true

		if info, err := os.Stat(javalibDir); err == nil && info.IsDir() {
			dirs = append(dirs, javalibDir)
		}
	}

	return dirs
}

// frameworkJARsAvailable returns true if at least one JAR directory is
// readable and contains a .jar file. This is a cheap check (readdir only,
// no ZIP parsing) to decide whether lazy DEX extraction is possible.
func frameworkJARsAvailable() bool {
	for _, dir := range jarDirectories() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".jar") {
				return true
			}
		}
	}
	return false
}

// frameworkFingerprint returns a string identifying the current set of
// framework JARs by their names and sizes. Changes when the OS is updated.
func frameworkFingerprint() string {
	var b strings.Builder
	for _, dir := range jarDirectories() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jar") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			fmt.Fprintf(&b, "%s/%s:%d;", dir, entry.Name(), info.Size())
		}
	}
	if b.Len() == 0 {
		return "no-jars"
	}
	return b.String()
}

// loadCachedTable reads a cached table from the given path.
// Returns nil if cache is missing, corrupted, or fingerprint doesn't match.
// The returned cachedTable contains both the VersionTable and the list
// of previously scanned JARs.
func loadCachedTable(
	cachePath string,
	fingerprint string,
) *cachedTable {
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil
	}

	var cached cachedTable
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&cached); err != nil {
		return nil
	}
	if cached.Fingerprint != fingerprint {
		return nil
	}

	table := VersionTable{}
	for desc, methods := range cached.Table {
		table[desc] = make(map[string]binder.TransactionCode)
		for method, code := range methods {
			table[desc][method] = binder.TransactionCode(code)
		}
	}
	return &cachedTable{
		Fingerprint:   cached.Fingerprint,
		ResolvedTable: table,
		ScannedJARs:   cached.ScannedJARs,
	}
}

// saveCachedTable writes a VersionTable and scanned JAR list to the given
// path with an atomic write (temp file + rename). It returns false, after one
// debug log, when the location cannot be written; callers then keep the
// table in memory only and stop trying (Android's /tmp is read-only).
func saveCachedTable(
	ctx context.Context,
	cachePath string,
	fingerprint string,
	table VersionTable,
	scannedJARs []string,
) bool {
	unwritable := func(err error) bool {
		logger.Debugf(ctx, "versionaware: cache %s is not writable, keeping transaction codes in memory: %v", cachePath, err)
		return false
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o755); err != nil {
		return unwritable(err)
	}

	raw := make(map[string]map[string]uint32)
	for desc, methods := range table {
		raw[desc] = make(map[string]uint32)
		for method, code := range methods {
			raw[desc][method] = uint32(code)
		}
	}

	cached := cachedTable{
		Fingerprint: fingerprint,
		Table:       raw,
		ScannedJARs: scannedJARs,
	}

	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(cached); err != nil {
		logger.Warnf(ctx, "versionaware: saveCachedTable: gob encode: %v", err)
		return true
	}

	tmpPath := cachePath + ".tmp"
	if err := os.WriteFile(tmpPath, buf.Bytes(), 0o644); err != nil {
		return unwritable(err)
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return unwritable(err)
	}
	return true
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

// ActiveTable returns the current version table.
// The returned map must not be modified by the caller.
func (t *Transport) ActiveTable() VersionTable {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.table
}

// Verify Transport implements binder.VersionAwareTransport.
var _ binder.VersionAwareTransport = (*Transport)(nil)
