package versionaware

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware/dex"
	"github.com/facebookincubator/go-belt/tool/logger"
)

// sourceInterface records one complete interface declaration and where it came from.
//
// Example: report conflicting declarations from two device JARs.
type sourceInterface struct {
	Path       string
	Codes      dex.TransactionCodes
	Signatures dex.MethodSignatures
	Conflict   string
}

// ResolveMethod selects a code and parameter signature together from the target.
// Explicit native profile overrides take priority over device JARs, which take
// priority over compiled revisions. Incomplete sources are not evidence of absence.
//
// Example: resolve checkService and choose its request layout before marshaling.
func (t *Transport) ResolveMethod(
	ctx context.Context,
	descriptor binder.Descriptor,
	method binder.MethodName,
) (binder.MethodMetadata, error) {
	if err := ctx.Err(); err != nil {
		return binder.MethodMetadata{}, binder.MethodResolutionError{Err: err}
	}
	d, m := string(descriptor), string(method)
	if d == surfaceComposerDescriptor && m == "captureDisplayById" && t.surfaceComposerCapture != binder.SurfaceComposerCaptureUnknown && t.surfaceComposerCapture != binder.SurfaceComposerCaptureAndroid14R35 {
		return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("%s.%s requires profile-aware CaptureDisplayByIdSync", d, m)}
	}
	if code := t.overrides.Resolve(d, m); code != 0 {
		metadata := binder.MethodMetadata{Code: code}
		if d == surfaceComposerDescriptor && t.surfaceComposerCapture != binder.SurfaceComposerCaptureUnknown {
			switch m {
			case "captureDisplayById":
				metadata.Signature = []string{"J", "Landroid/gui/CaptureArgs;", "Landroid/gui/IScreenCaptureListener;"}
			case "getPhysicalDisplayIds":
				metadata.Signature = []string{}
			}
		}
		return metadata, nil
	}
	source, ok, err := t.deviceMethodSource(ctx, d)
	if err != nil {
		return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("resolve %s.%s: %w", d, m, err)}
	}
	if ok {
		if source.Conflict != "" {
			return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("conflicting declarations for %s in %s and %s", d, source.Path, source.Conflict)}
		}
		if code := source.Codes[m]; code != 0 {
			signature, known := source.Signatures[m]
			if known && signature == nil {
				signature = []string{} // gob decodes a known-empty list as nil
			}
			return binder.MethodMetadata{Code: binder.TransactionCode(code), Signature: slices.Clone(signature)}, nil
		}
		return binder.MethodMetadata{}, fmt.Errorf("%s.%s in %s: %w", d, m, source.Path, binder.ErrUnknownMethod)
	}
	return t.resolveCompiledMethod(d, m)
}

// deviceMethodSource publishes a complete scan, never a partial or failed scan.
//
// Example: retry a lookup after a JAR becomes readable instead of caching absence.
func (t *Transport) deviceMethodSource(
	ctx context.Context,
	descriptor string,
) (sourceInterface, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sourceMethods == nil {
		dirs := t.sourceDirectories
		if dirs == nil {
			// A Linux binary can be deployed on Android; the filesystem is the authority.
			_, markerErr := os.Stat("/system/bin/getprop")
			switch {
			case t.androidMethodSources || runtime.GOOS == "android" || markerErr == nil:
				var err error
				dirs, err = discoverMethodDirectories("/proc/mounts", apexMountPrefix)
				if err != nil {
					return sourceInterface{}, false, err
				}
			case !errors.Is(markerErr, os.ErrNotExist):
				return sourceInterface{}, false, fmt.Errorf("inspect Android environment: %w", markerErr)
			}
		}
		paths, fingerprint, err := methodSourceInventory(ctx, dirs)
		if err != nil {
			return sourceInterface{}, false, err
		}
		if cached := readMethodCache(ctx, t.cachePath, fingerprint); cached != nil {
			t.sourceMethods = cached
		} else {
			methods, err := scanMethodSources(ctx, paths)
			if err != nil {
				return sourceInterface{}, false, err
			}
			t.sourceMethods = methods
			if err := writeMethodCache(t.cachePath, fingerprint, methods); err != nil {
				logger.Debugf(ctx, "cannot persist framework method metadata; using memory: %v", err)
			}
		}
		t.deviceInventoryComplete = len(dirs) != 0
	}
	source, ok := t.sourceMethods[descriptor]
	return source, ok, nil
}

// discoverMethodDirectories finds the framework directory and Java directories in the mounted APEX inventory.
//
// Example: scan /proc/mounts for Bluetooth's Java directory under /apex/.
func discoverMethodDirectories(
	mountFile string,
	mountPrefix string,
) ([]string, error) {
	data, err := os.ReadFile(mountFile)
	if err != nil {
		return nil, fmt.Errorf("read APEX mount inventory: %w", err)
	}
	dirs := []string{frameworkJARDir}
	seen := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		mount := fields[1]
		if !strings.HasPrefix(mount, mountPrefix) || strings.Contains(mount, "@") || seen[mount] {
			continue
		}
		seen[mount] = true
		dir, err := apexJavaDirectory(mount)
		if err != nil {
			return nil, err
		}
		if dir != "" {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}

// apexJavaDirectory returns the Java directory, or an empty path for a mount without Java.
//
// Example: skip a file bind mount beside active APEX modules without hiding a broken Java path.
func apexJavaDirectory(mount string) (string, error) {
	dir := filepath.Join(mount, "javalib")
	var mountErr error
	switch _, err := os.Stat(dir); {
	case err == nil:
		return dir, nil
	case errors.Is(err, os.ErrNotExist):
		return "", nil
	case errors.Is(err, syscall.ENOTDIR):
		var info os.FileInfo
		info, mountErr = os.Stat(mount)
		if mountErr == nil && !info.IsDir() {
			return "", nil
		}
		fallthrough
	default:
		discoveryErr := fmt.Errorf("inspect Java directory %s: %w", dir, err)
		if mountErr != nil {
			return "", errors.Join(discoveryErr, mountErr)
		}
		return "", discoveryErr
	}
}

// methodSourceInventory enumerates every applicable JAR before reading DEX.
//
// Example: invalidate the cache on firmware or APEX update.
func methodSourceInventory(
	ctx context.Context,
	dirs []string,
) ([]string, string, error) {
	var paths []string
	var fingerprint strings.Builder
	fingerprint.WriteString("method-index:1\n")
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, "", fmt.Errorf("enumerate framework JARs in %s: %w", dir, err)
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jar") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			file, err := os.Open(path)
			if err != nil {
				return nil, "", fmt.Errorf("open framework JAR %s: %w", path, err)
			}
			info, statErr := file.Stat()
			if err := errors.Join(statErr, file.Close()); err != nil {
				return nil, "", fmt.Errorf("inspect framework JAR %s: %w", path, err)
			}
			paths = append(paths, path)
			fmt.Fprintf(&fingerprint, "%q:%d:%s\n", path, info.Size(), info.ModTime().UTC().String())
		}
	}
	return paths, fingerprint.String(), nil
}

// scanMethodSources reads each JAR once and preserves matching code and signatures.
//
// Example: a resource-only JAR contributes no declarations; an unreadable JAR fails the scan.
func scanMethodSources(
	ctx context.Context,
	paths []string,
) (map[string]sourceInterface, error) {
	methods := map[string]sourceInterface{}
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		contents, err := dex.ExtractAllFromJAR(path)
		if err != nil {
			return nil, fmt.Errorf("extract method metadata from %s: %w", path, err)
		}
		if contents == nil {
			continue
		}
		for descriptor, codes := range contents.Codes {
			sigs := contents.Signatures[descriptor]
			current, present := methods[descriptor]
			if !present {
				methods[descriptor] = sourceInterface{Path: path, Codes: codes, Signatures: sigs}
				continue
			}
			if current.Conflict == "" && (!maps.Equal(current.Codes, codes) || !maps.EqualFunc(current.Signatures, sigs, sameParameterSignature)) {
				current.Conflict = path
				methods[descriptor] = current
			}
		}
	}
	return methods, nil
}

// sameParameterSignature compares parameter layouts including completeness.
//
// Example: unknown is not the same declaration as zero arguments.
func sameParameterSignature(
	a []string,
	b []string,
) bool {
	return (a == nil) == (b == nil) && slices.Equal(a, b)
}

// resolveCompiledMethod accepts only a selected revision or agreement across all candidates.
//
// Example: one matching code among several disagreeing revisions is not proof.
func (t *Transport) resolveCompiledMethod(
	descriptor string,
	method string,
) (binder.MethodMetadata, error) {
	revisions := Revisions[t.apiLevel]
	if t.Revision != "" {
		revisions = []Revision{t.Revision}
	}
	var agreedCode binder.TransactionCode
	var agreedDescriptor bool
	for i, revision := range revisions {
		table, found := Tables[revision]
		if !found {
			return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("no compiled table for revision %s", revision)}
		}
		methods := table.MethodsForDescriptor(descriptor)
		var code binder.TransactionCode
		for _, candidate := range methods {
			if candidate.Method == method {
				code = candidate.Code
				break
			}
		}
		if i == 0 {
			agreedCode, agreedDescriptor = code, methods != nil
			continue
		}
		if code != agreedCode || (methods != nil) != agreedDescriptor {
			return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("compiled revisions disagree on %s.%s for API %d", descriptor, method, t.apiLevel)}
		}
	}
	switch {
	case agreedCode != 0:
		return binder.MethodMetadata{Code: agreedCode}, nil
	case agreedDescriptor:
		return binder.MethodMetadata{}, fmt.Errorf("%s.%s: %w", descriptor, method, binder.ErrUnknownMethod)
	}
	code, known, inventoryComplete := t.supplementalMethod(descriptor, method)
	switch {
	case code != 0:
		return binder.MethodMetadata{Code: code}, nil
	case known:
		return binder.MethodMetadata{}, fmt.Errorf("%s.%s: %w", descriptor, method, binder.ErrUnknownMethod)
	case inventoryComplete || len(revisions) != 0:
		return binder.MethodMetadata{}, fmt.Errorf("%s: %w", descriptor, binder.ErrUnknownDescriptor)
	default:
		return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("no applicable method authority for %s.%s on API %d", descriptor, method, t.apiLevel)}
	}
}

// supplementalMethod snapshots the supplemental answer and device inventory authority.
//
// Example: distinguish an absent method from an unverified absence.
func (t *Transport) supplementalMethod(
	descriptor string,
	method string,
) (binder.TransactionCode, bool, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	methods, known := t.supplemental[descriptor]
	return methods[method], known, t.deviceInventoryComplete
}

// methodCache persists only complete device declarations, never compiled or
// caller-installed results, which belong to different sources.
//
// Example: reject a code-only cache from an earlier extraction epoch.
type methodCache struct {
	Fingerprint string
	Interfaces  map[string]sourceInterface
}

// readMethodCache returns a snapshot for the current inventory, if available.
//
// Example: missing or stale cache bytes cause a fresh DEX scan.
func readMethodCache(
	ctx context.Context,
	path string,
	fingerprint string,
) map[string]sourceInterface {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		logger.Debugf(ctx, "cannot read method cache %s: %v", path, err)
		return nil
	}
	var cached methodCache
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&cached); err != nil {
		logger.Debugf(ctx, "cannot decode method cache %s: %v", path, err)
		return nil
	}
	if cached.Fingerprint != fingerprint {
		return nil
	}
	return cached.Interfaces
}

// writeMethodCache atomically publishes a complete cache.
//
// Example: simultaneous daemon startup does not expose a partially written cache.
func writeMethodCache(
	path string,
	fingerprint string,
	methods map[string]sourceInterface,
) (result error) {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".binder-methods-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	// Report a failed cleanup without obscuring the original write failure.
	//
	// Example: remove an incomplete cache when encoding fails.
	defer func() {
		if result != nil {
			result = errors.Join(result, os.Remove(name))
		}
	}()
	snapshot := methodCache{Fingerprint: fingerprint, Interfaces: methods}
	if err := errors.Join(gob.NewEncoder(tmp).Encode(snapshot), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(name, path)
}
