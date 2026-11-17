package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// NativeGoCommand retains actual caller inputs for metadata, not admission authority.
// Files is the ACTUAL inherited descriptor layout (including stdio and nil holes),
// supplied by the entry boundary. Metadata stdout alone is replaced with a pipe.
// No guessed all-FD closure/stdio-only fallback or wrapper transparency is inferred.
//
// Example: preserve caller jobserver/credential descriptors at their exact numbers.
type NativeGoCommand struct {
	Caller *NativeCaller
	Argv0 string
	Files []*os.File
}

// nativeQueryOutput carries actual bytes/read error from the owned pipe reader.
//
// Example: cancellation closes that pipe rather than waiting forever on a stray writer.
type nativeQueryOutput struct {
	data []byte
	err error
}

// nativeQueryWait carries direct-child completion, not family or filesystem authority.
//
// Example: descendant/service settlement remains a separate caller effect obligation.
type nativeQueryWait struct {
	state *os.ProcessState
	err error
}

// Output invokes the actual selected executable with unchanged original environment.
// This backend requires a working parent proc-fd namespace; unavailable hosts fail
// explicitly, never fall back to an unbound cwd pathname. No host-wide support or
// descendant custody claim follows; an alternative required-host backend remains work.
//
// Example: native env queries see true caller PATH/GOENV/toolchain policy.
func (n NativeGoCommand) Output(
	ctx context.Context,
	args ...string,
) ([]byte, error) {
	if n.Caller == nil { return nil, errors.New("native metadata requires actual caller resources") }
	return n.OutputEnvironment(ctx, n.Caller.environment, args...)
}

// OutputEnvironment permits only an explicitly described derived query environment.
// It never mutates the captured original vector or silently inherits empty input.
//
// Example: cache-location query may use account HOME without changing generation HOME.
func (n NativeGoCommand) OutputEnvironment(
	ctx context.Context,
	environment []string,
	args ...string,
) (_ []byte, result error) {
	if n.Caller == nil || n.Argv0 == "" || len(n.Files) < 3 { return nil, errors.New("native metadata requires caller, argv0 and actual descriptor layout") }
	if err := ctx.Err(); err != nil { return nil, err }
	caller := n.Caller
	caller.mu.Lock()
	defer caller.mu.Unlock()
	argv, attributes, err := n.nativeProcessLocked(environment, args...)
	if err != nil { return nil, err }
	reader, writer, err := os.Pipe()
	if err != nil { return nil, err }
	defer closeNativeQueryReader(&reader, &result)
	attributes.Files[1] = writer
	process, err := os.StartProcess(caller.program, argv, attributes)
	if err != nil { return nil, errors.Join(err, writer.Close()) }
	if err := writer.Close(); err != nil {
		killErr := process.Kill()
		_, waitErr := process.Wait()
		return nil, errors.Join(err, killErr, waitErr)
	}
	outputs := make(chan nativeQueryOutput, 1)
	waits := make(chan nativeQueryWait, 1)
	go readNativeQueryOutput(reader, outputs)
	go waitNativeQueryProcess(process, waits)
	var output nativeQueryOutput
	var waited nativeQueryWait
	gotOutput, gotWait := false, false
	for !gotOutput || !gotWait {
		select {
		case output = <-outputs:
			gotOutput = true
			outputs = nil
		case waited = <-waits:
			gotWait = true
			waits = nil
		case <-ctx.Done():
			killErr := process.Kill()
			closeErr := reader.Close()
			reader = nil
			if !gotWait { waited = <-waits }
			if !gotOutput { output = <-outputs }
			return nil, errors.Join(ctx.Err(), killErr, closeErr, waited.err, output.err)
		}
	}
	if waited.err != nil || output.err != nil { return nil, errors.Join(waited.err, output.err) }
	if !waited.state.Success() { return nil, fmt.Errorf("native selected metadata command: %s", waited.state.String()) }
	return output.data, nil
}

// readNativeQueryOutput owns no extra descriptor; the command closes its reader.
//
// Example: actual stdout bytes are not normalized through a string/JSON bridge.
func readNativeQueryOutput(
	reader *os.File,
	outputs chan<- nativeQueryOutput,
) {
	data, err := io.ReadAll(reader)
	outputs <- nativeQueryOutput{data:data, err:err}
}

// waitNativeQueryProcess waits only the process this command actually started.
//
// Example: direct completion is never relabeled as descendant or cleanup permission.
func waitNativeQueryProcess(
	process *os.Process,
	waits chan<- nativeQueryWait,
) {
	state, err := process.Wait()
	waits <- nativeQueryWait{state:state, err:err}
}

// closeNativeQueryReader releases a still-owned reader exactly once.
//
// Example: cancellation already closed the pipe and does not add ErrClosed noise.
func closeNativeQueryReader(
	reader **os.File,
	result *error,
) {
	if *reader != nil { *result = errors.Join(*result, (*reader).Close()) }
}

// nativeProcessLocked prepares the SAME native cwd/executable/env/FD boundary for
// queries and batches. The caller holds n.Caller.mu through actual StartProcess.
// Returned Files is owned slice data; its actual descriptors remain borrowed.
//
// Example: replacing only query stdout does not silently drop other inherited FDs.
func (n NativeGoCommand) nativeProcessLocked(
	environment []string,
	args ...string,
) ([]string, *os.ProcAttr, error) {
	caller := n.Caller
	if caller.directory == nil { return nil, nil, errors.New("native caller is closed") }
	cwd := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), caller.directory.Fd())
	held, err := caller.directory.Stat()
	if err != nil { return nil, nil, err }
	mapped, err := os.Stat(cwd)
	if err != nil { return nil, nil, fmt.Errorf("native metadata cwd descriptor backend unavailable: %w", err) }
	if !os.SameFile(held, mapped) { return nil, nil, errors.New("native metadata cwd descriptor differs") }
	selected, err := os.Stat(caller.program)
	if err != nil { return nil, nil, err }
	if !os.SameFile(caller.programIdentity, selected) || caller.programIdentity.Mode() != selected.Mode() || caller.programIdentity.Size() != selected.Size() || !caller.programIdentity.ModTime().Equal(selected.ModTime()) { return nil, nil, errors.New("native metadata selected executable changed") }
	if environment == nil { environment = []string{} }
	argv := make([]string, len(args)+1)
	argv[0] = n.Argv0
	copy(argv[1:], args)
	return argv, &os.ProcAttr{Dir:cwd, Env:environment, Files:append([]*os.File(nil), n.Files...)}, nil
}
