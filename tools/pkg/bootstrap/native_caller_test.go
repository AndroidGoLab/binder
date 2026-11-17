package bootstrap

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Native transport fixtures use a subprocess only for successful terminal exec.
//
// Example: the parent test remains alive to observe exact native output bytes.
const (
	nativeCallerFixtureEnvironment = "BINDER_NATIVE_CALLER_FIXTURE"
	nativeCallerExecutableMode = 0700
)

// TestCaptureNativeCallerPreservesValues exercises capture without env normalization.
//
// Example: empty, absent, duplicate and nonUTF8 values retain their exact input order.
func TestCaptureNativeCallerPreservesValues(t *testing.T) {
	t.Parallel()
	program := filepath.Join(t.TempDir(), "selected-tool")
	require.NoError(t, os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), nativeCallerExecutableMode))
	environment := []string{"VALUE=one\n"+string([]byte{0xff}), "EMPTY=", "VALUE=second", "GOFLAGS=-mod=mod"}
	caller, err := CaptureNativeCaller(program, environment)
	require.NoError(t, err)
	// Release only resources acquired by this fixture's capture.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	require.Equal(t, environment, caller.Environment())
	require.Equal(t, program, caller.SelectedExecutable())
	captured := caller.Environment()
	captured[0] = "mutated"
	require.Equal(t, environment, caller.Environment())
	actual, err := os.Stat(caller.PhysicalCWD())
	require.NoError(t, err)
	current, err := os.Stat(".")
	require.NoError(t, err)
	require.True(t, os.SameFile(actual, current))
}

// TestNativeCallerTerminalExec observes actual successful exec in a disposable child.
// It never invokes Go, a project generator, or a fake Go metadata implementation.
//
// Example: a renamed held directory still determines cwd and raw argv/env reach sh.
func TestNativeCallerTerminalExec(t *testing.T) {
	if os.Getenv(nativeCallerFixtureEnvironment) == "1" {
		arguments := flag.Args()
		require.GreaterOrEqual(t, len(arguments), 3)
		directory, err := os.Open(arguments[1])
		require.NoError(t, err)
		require.NoError(t, os.Rename(arguments[1], arguments[1]+"-held"))
		require.NoError(t, os.Mkdir(arguments[1], 0700))
		environment := []string{"VALUE=line\n"+string([]byte{0xff}), "EMPTY=", "PWD=/not-the-held-directory", "PATH=/usr/bin:/bin"}
		caller, err := CaptureNativeCaller(arguments[0], environment)
		require.NoError(t, err)
		err = caller.ExecAt(directory, append([]string{"fixture-tool"}, arguments[2:]...))
		t.Fatalf("terminal exec returned instead of replacing fixture: %v", err)
	}
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	target := filepath.Join(root, "target\n")
	require.NoError(t, os.Mkdir(origin, 0700))
	require.NoError(t, os.Mkdir(target, 0700))
	program := filepath.Join(root, "selected-tool")
	script := "#!/bin/sh\nprintf '%s\\0' \"$PWD\" \"$VALUE\" \"${EMPTY+x}\" \"${ABSENT+x}\" \"$PATH\"\nprintf '%s\\0' \"$@\"\nprintf retained-fd >&3\n"
	require.NoError(t, os.WriteFile(program, []byte(script), nativeCallerExecutableMode))
	self, err := os.Executable()
	require.NoError(t, err)
	argument := "run\n"+string([]byte{0xff})
	command := exec.Command(self, "-test.run=^TestNativeCallerTerminalExec$", "--", program, target, argument, "-exec=kept", "-n", "-buildvcs=true")
	command.Dir = origin
	command.Env = append(os.Environ(), nativeCallerFixtureEnvironment+"=1")
	probePath := filepath.Join(root, "inherited-fd")
	probe, err := os.Create(probePath)
	require.NoError(t, err)
	// The parent owns this descriptor; terminal transport must preserve child fd3.
	t.Cleanup(func() { require.NoError(t, probe.Close()) })
	command.ExtraFiles = []*os.File{probe}
	output, err := command.Output()
	require.NoError(t, err)
	values := bytes.Split(output, []byte{0})
	require.Equal(t, [][]byte{[]byte(target+"-held"), []byte("line\n"+string([]byte{0xff})), []byte("x"), {}, []byte("/usr/bin:/bin"), []byte(argument), []byte("-exec=kept"), []byte("-n"), []byte("-buildvcs=true"), {}}, values)
	probeBytes, err := os.ReadFile(probePath)
	require.NoError(t, err)
	require.Equal(t, []byte("retained-fd"), probeBytes)
}

// TestNativeCallerExecFailureRestoresDirectory checks the actual failure path.
// Not parallel: terminal exec temporarily changes this process's cwd before failure.
//
// Example: ENOEXEC does not leave subsequent caller work in a private target root.
func TestNativeCallerExecFailureRestoresDirectory(t *testing.T) {
	program := filepath.Join(t.TempDir(), "invalid-executable")
	require.NoError(t, os.WriteFile(program, []byte("not an executable image\n"), nativeCallerExecutableMode))
	caller, err := CaptureNativeCaller(program, []string{"EMPTY="})
	require.NoError(t, err)
	// Close this capture after the actual failed exec and cwd restoration.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	before, err := os.Stat(".")
	require.NoError(t, err)
	directory, err := os.Open(t.TempDir())
	require.NoError(t, err)
	// Release only the target directory opened by this fixture.
	t.Cleanup(func() { require.NoError(t, directory.Close()) })
	require.Error(t, caller.ExecAt(directory, []string{"invalid-executable"}))
	after, err := os.Stat(".")
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after))
}

// TestCaptureNativeCallerUsesCapturedPATH avoids ambient lookup and read permissions.
//
// Example: an execute-only selected program in a byte-containing PATH remains selected.
func TestCaptureNativeCallerUsesCapturedPATH(t *testing.T) {
	t.Parallel()
	directory := filepath.Join(t.TempDir(), "tools\n"+string([]byte{0xff}))
	require.NoError(t, os.Mkdir(directory, 0700))
	program := filepath.Join(directory, "selected-tool")
	require.NoError(t, os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), nativeCallerExecutableMode))
	require.NoError(t, os.Chmod(program, 0111))
	environment := []string{"PATH="+directory, "EMPTY="}
	caller, err := CaptureNativeCaller("selected-tool", environment)
	require.NoError(t, err)
	// Close only the capture created for this PATH selection.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	require.Equal(t, program, caller.SelectedExecutable())
	require.Equal(t, environment, caller.Environment())
}
