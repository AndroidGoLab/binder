package bootstrap

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// nativeExecDirectory serializes cwd transitions made by this terminal transport.
// It does not govern unrelated callers of os.Chdir in the surrounding program.
//
// Example: a failed native exec restores the previous directory before unlocking.
var nativeExecDirectory sync.Mutex

// NativeCaller owns the actual captured directory and immutable native input data.
// It is not flag admission, executable provenance, sandbox or publication authority.
// Environment is supplied explicitly by the entry boundary without serialization;
// an empty slice means empty environment, never silently inherit or normalize.
//
// Example: actual Go run retains native -exec/VCS/cross/-n semantics by delegation.
type NativeCaller struct {
	mu sync.Mutex
	directory *os.File
	physicalCWD string
	environment []string
	program string
	programIdentity fs.FileInfo
}

// CaptureNativeCaller retains cwd and resolves exactly one selected executable.
// Environment bytes/order/duplicates/unset-versus-empty are copied unchanged.
// Relative executable paths retain kernel symlink/.. semantics, not lexical clean.
// No executable wrapper transparency or effective build flags are inferred.
//
// Example: pass the actual entry's selected Go and native environment vector.
func CaptureNativeCaller(
	selectedExecutable string,
	environment []string,
) (_ *NativeCaller, result error) {
	for _, value := range environment {
		if strings.IndexByte(value, 0) >= 0 { return nil, errors.New("native environment contains NUL") }
	}
	directory, err := os.Open(".")
	if err != nil { return nil, err }
	defer releaseFailedNativeCapture(directory, &result)
	held, err := directory.Stat()
	if err != nil { return nil, err }
	workingName, err := os.Getwd()
	if err != nil { return nil, err }
	physicalCWD, err := filepath.EvalSymlinks(workingName)
	if err != nil { return nil, err }
	named, err := os.Stat(physicalCWD)
	if err != nil { return nil, err }
	if !held.IsDir() || !os.SameFile(held, named) { return nil, errors.New("native cwd name differs from held directory") }
	program, identity, err := resolveNativeProgram(selectedExecutable, physicalCWD, environment)
	if err != nil { return nil, err }
	return &NativeCaller{directory:directory, physicalCWD:physicalCWD, environment:append([]string(nil), environment...), program:program, programIdentity:identity}, nil
}

// releaseFailedNativeCapture closes only an unsuccessful constructor's descriptor.
//
// Example: failed selected-tool lookup does not leak the already captured cwd.
func releaseFailedNativeCapture(
	directory *os.File,
	result *error,
) {
	if *result != nil { *result = errors.Join(*result, directory.Close()) }
}

// nativeAbsolute resolves relative spelling without cleaning symlink/.. components.
//
// Example: ./tools/link/../go keeps its original kernel path interpretation.
func nativeAbsolute(
	path string,
	cwd string,
) string {
	if filepath.IsAbs(path) { return path }
	if path == "" { return cwd }
	return cwd+string(filepath.Separator)+path
}

// inspectNativeProgram uses the platform's executable-access lookup on one filename.
// Passing an absolute filename avoids exec.LookPath's ambient PATH/ErrDot behavior.
//
// Example: a current-directory PATH selection remains a supported native filename.
func inspectNativeProgram(path string) (string, fs.FileInfo, error) {
	resolved, err := exec.LookPath(path)
	if err != nil { return "", nil, err }
	identity, err := os.Stat(resolved)
	if err != nil { return "", nil, err }
	if !identity.Mode().IsRegular() { return "", nil, errors.New("selected native executable is not regular") }
	return resolved, identity, nil
}

// resolveNativeProgram consumes only the captured PATH, retaining empty components.
// Absence of PATH is not replaced with a guessed default executable search path.
//
// Example: an entry shell can pass its already-resolved absolute selection directly.
func resolveNativeProgram(
	selected string,
	cwd string,
	environment []string,
) (string, fs.FileInfo, error) {
	if selected == "" || strings.IndexByte(selected, 0) >= 0 { return "", nil, errors.New("native executable must be one nonempty filename") }
	if strings.ContainsRune(selected, filepath.Separator) { return inspectNativeProgram(nativeAbsolute(selected, cwd)) }
	var path string
	found := false
	for _, value := range environment {
		if strings.HasPrefix(value, "PATH=") { path = strings.TrimPrefix(value, "PATH="); found = true; break }
	}
	if !found { return "", nil, errors.New("selected executable requires captured PATH or explicit pathname") }
	var lastFailure error
	for _, component := range strings.Split(path, string(os.PathListSeparator)) {
		candidate := nativeAbsolute(component, cwd)+string(filepath.Separator)+selected
		resolved, identity, err := inspectNativeProgram(candidate)
		if err == nil { return resolved, identity, nil }
		lastFailure = err
	}
	return "", nil, fmt.Errorf("resolve native executable %q: %w", selected, lastFailure)
}

// Environment returns an independent copy of the original native vector.
// No values are logged, folded, parsed, sorted or rewritten for child convenience.
//
// Example: EMPTY= remains present and duplicate keys keep their original order.
func (c *NativeCaller) Environment() []string {
	return append([]string(nil), c.environment...)
}

// PhysicalCWD returns observed naming, not a substitute for the held directory.
//
// Example: subsequent directory rename does not redirect Exec's actual cwd.
func (c *NativeCaller) PhysicalCWD() string { return c.physicalCWD }

// SelectedExecutable returns lexical native selection, not source authentication.
//
// Example: a selected wrapper/symlink is not replaced by a guessed GOROOT/bin/go.
func (c *NativeCaller) SelectedExecutable() string { return c.program }

// Close releases only this capture's cwd descriptor, never caller streams or data.
//
// Example: closing capture is not snapshot deletion or process-family settlement.
func (c *NativeCaller) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.directory == nil { return nil }
	err := c.directory.Close()
	c.directory = nil
	return err
}

// Exec terminally replaces this process at its actual captured original cwd.
// Success never returns; failure leaves the previous actual cwd restored.
//
// Example: argv can contain native go run flags without emulating their semantics.
func (c *NativeCaller) Exec(argv []string) error { return c.ExecAt(nil, argv) }

// ExecAt terminally delegates unchanged native argv/env at a held directory.
// Nil directory selects the owned original cwd; nonnil directory is borrowed and
// must be an actual retained resource, not a pathname/metadata permission token.
// syscall.Exec preserves native inherited-FD/stdio semantics and does not dedup
// environment like exec.Cmd.Env. Owned Go-opened descriptors are CLOEXEC.
// This API changes process-global cwd only during terminal handoff and failure
// restoration, serialized with this API but not unrelated os.Chdir calls.
// No spawn, detached-child custody, flag admission, go-run PATH restoration,
// sandbox or atomic protection against external executable changes is claimed.
//
// Example: a trusted child bridge may use a held private directory, then actual
// selected Go handles -exec, cross execution, VCS, -n/-x/-work and toolchain logic.
func (c *NativeCaller) ExecAt(
	directory *os.File,
	argv []string,
) (result error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.directory == nil { return errors.New("native caller capture is closed") }
	if len(argv) == 0 { return errors.New("native execution requires explicit argv including argv0") }
	currentProgram, err := os.Stat(c.program)
	if err != nil { return err }
	if !os.SameFile(c.programIdentity, currentProgram) || c.programIdentity.Mode() != currentProgram.Mode() || c.programIdentity.Size() != currentProgram.Size() || !c.programIdentity.ModTime().Equal(currentProgram.ModTime()) { return errors.New("selected native executable changed since capture") }
	if directory == nil { directory = c.directory }
	nativeExecDirectory.Lock()
	defer nativeExecDirectory.Unlock()
	previous, err := os.Open(".")
	if err != nil { return err }
	defer closeNativeDirectory(previous, &result)
	if err := directory.Chdir(); err != nil { return err }
	defer restoreNativeDirectory(previous, &result)
	return syscall.Exec(c.program, argv, c.environment)
}

// restoreNativeDirectory joins actual cwd restoration with the failed exec error.
//
// Example: failure to restore is reported, never hidden behind the execution error.
func restoreNativeDirectory(
	directory *os.File,
	result *error,
) { *result = errors.Join(*result, directory.Chdir()) }

// closeNativeDirectory joins release of a transport-owned temporary directory.
//
// Example: a failed exec does not leak its prior-cwd restoration descriptor.
func closeNativeDirectory(
	directory *os.File,
	result *error,
) { *result = errors.Join(*result, directory.Close()) }
