package bootstrap

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Native query witness uses real selected Go, not a fake env implementation.
//
// Example: its source is unrun here; actual cache/toolchain effects require Main authority.
const (
	nativeQueryFixtureDeadline = 30 * time.Second
)

// TestNativeGoFieldActualProtocol exercises the actual selected Go env stdout protocol.
// Test-only explicit settings isolate the GOFLAGS fixture, not launcher behavior.
//
// Example: normal toolchain selection with two env keys preserves trailing newline.
func TestNativeGoFieldActualProtocol(t *testing.T) {
	t.Parallel()
	selected, err := exec.LookPath("go")
	require.NoError(t, err)
	var environment []string
	for _, value := range os.Environ() {
		if strings.HasPrefix(value, "GOFLAGS=") || strings.HasPrefix(value, "GOENV=") { continue }
		environment = append(environment, value)
	}
	flags := "'-tags=one two'\n"
	environment = append(environment, "GOENV=off", "GOFLAGS="+flags)
	caller, err := CaptureNativeCaller(selected, environment)
	require.NoError(t, err)
	// Release only this query fixture's native caller resources.
	t.Cleanup(func() { require.NoError(t, caller.Close()) })
	command := NativeGoCommand{Caller:caller, Argv0:"go", Files:[]*os.File{os.Stdin, os.Stdout, os.Stderr}}
	ctx, cancel := context.WithTimeout(context.Background(), nativeQueryFixtureDeadline)
	defer cancel()
	data, err := command.Output(ctx, "env", "GOFLAGS", nativeGoEmptyField)
	require.NoError(t, err)
	actual, err := decodeNativeGoField(data)
	require.NoError(t, err)
	require.Equal(t, flags, actual)
	require.Equal(t, environment, caller.Environment())
}
