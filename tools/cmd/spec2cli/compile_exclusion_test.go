package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	// cliCompileCommands models the generated command boundary rather than depending on a large CLI tree.
	//
	// Example: a diagnostic on the first return must not select the adjacent Second proxy call.
	cliCompileCommands = `package example

func newCmdExample_First() *cobra.Command {
	return &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			svc, err := conn.FindServiceByDescriptor(ctx, "example.IFoo")
			svcProxy := example.NewFooProxy(svc)
			_, err = svcProxy.First(ctx)
			return err
		},
	}
}

func newCmdExample_Second() *cobra.Command {
	return &cobra.Command{
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			svc, err := conn.FindServiceByDescriptor(ctx, "example.IFoo")
			svcProxy := example.NewFooProxy(svc)
			_, err = svcProxy.Second(ctx)
			return err
		},
	}
}
`
	// cliCompileFirstReturn identifies an error inside First after its typed proxy call.
	//
	// Example: a broken result conversion is reported on the return rather than the call.
	cliCompileFirstReturn = 10
)

// installCLICompileProbe sets a per-test subprocess boundary for controlled compiler diagnostics.
//
// Example: verifyAndExclude observes a real exit status with deliberately malformed compiler output.
func installCLICompileProbe(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	tool := "#!/bin/sh\nprintf '%s' \"$BINDER_TEST_COMPILER_DIAGNOSTICS\" >&2\nexit \"${BINDER_TEST_COMPILER_EXIT:-17}\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "go"), []byte(tool), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BINDER_TEST_COMPILER_EXIT", "17")

	previous := goProxyMethodsWithInterfaceParams
	// Restore the caller's prior inventory after exercising its replacement.
	//
	// Example: fixture exclusions cannot affect another spec2cli test.
	t.Cleanup(func() { goProxyMethodsWithInterfaceParams = previous })
}

// TestCLICompileExclusionUsesOnlyCompleteDiagnostics checks atomic mapping of failed builds.
//
// Example: one valid command diagnostic does not justify exclusion if another diagnostic is unmapped.
func TestCLICompileExclusionUsesOnlyCompleteDiagnostics(t *testing.T) {
	installCLICompileProbe(t)
	t.Chdir(t.TempDir())
	output := "cli-output"
	path := filepath.Join(output, "gen", "example", "commands.go")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), cliFixtureDirMode))
	require.NoError(t, os.WriteFile(path, []byte(cliCompileCommands), cliFixtureFileMode))

	firstKey := modulePath + "/example:First"
	preservedKey := modulePath + "/example:AlreadyExcluded"
	valid := fmt.Sprintf("%s:%d:4: invalid command result\n", path, cliCompileFirstReturn)
	prefixLine := fmt.Sprintf("%s:%djunk:4: invalid command result\n", path, cliCompileFirstReturn)
	unrelated := "outside.go:3:5: undefined: value\n"
	for _, tc := range []struct {
		Name        string
		Diagnostics string
		Exit        string
		Excluded    int
		BuildError  bool
	}{
		{Name: "successful build", Exit: "0"},
		{Name: "enclosing command", Diagnostics: "# example\n" + valid, Excluded: 1},
		{Name: "unrelated file", Diagnostics: unrelated, BuildError: true},
		{Name: "path suffix only", Diagnostics: "other-" + valid, BuildError: true},
		{Name: "no enclosing command", Diagnostics: path + ":1:1: invalid package declaration\n", BuildError: true},
		{Name: "line number with invalid suffix", Diagnostics: prefixLine, BuildError: true},
		{Name: "zero line number", Diagnostics: path + ":0:4: invalid command result\n", BuildError: true},
		{Name: "out-of-range line number", Diagnostics: path + ":500:4: invalid command result\n", BuildError: true},
		{Name: "truncated diagnostic", Diagnostics: path + ":10\n", BuildError: true},
		{Name: "targeted and unrelated", Diagnostics: valid + unrelated, BuildError: true},
		{Name: "targeted and malformed", Diagnostics: valid + prefixLine, BuildError: true},
		{Name: "targeted and outside command", Diagnostics: valid + path + ":1:1: invalid package declaration\n", BuildError: true},
	} {
		t.Run(tc.Name,
			// Observe preservation of the build cause and all-or-nothing exclusions.
			//
			// Example: a partial invalid diagnostic leaves the original exclusion set intact.
			func(t *testing.T) {
				t.Setenv("BINDER_TEST_COMPILER_DIAGNOSTICS", tc.Diagnostics)
				if tc.Exit != "" {
					t.Setenv("BINDER_TEST_COMPILER_EXIT", tc.Exit)
				}
				goProxyMethodsWithInterfaceParams = map[string]bool{preservedKey: true}
				want := map[string]bool{preservedKey: true}
				if tc.Excluded == 1 {
					want[firstKey] = true
				}

				excluded, err := verifyAndExclude(output)
				if tc.BuildError {
					var buildErr *exec.ExitError
					require.ErrorAs(t, err, &buildErr)
					require.Equal(t, 17, buildErr.ExitCode())
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, tc.Excluded, excluded)
				require.Equal(t, want, goProxyMethodsWithInterfaceParams)
			},
		)
	}
}

// TestCLICompileExclusionRequiresCompleteGeneratedInventory keeps walk and read failures distinct.
//
// Example: an unreadable commands.go prevents even a valid diagnostic in a readable sibling from excluding a command.
func TestCLICompileExclusionRequiresCompleteGeneratedInventory(t *testing.T) {
	installCLICompileProbe(t)
	t.Chdir(t.TempDir())
	output := "cli-output"
	genDir := filepath.Join(output, "gen")
	path := filepath.Join(genDir, "example", "commands.go")
	t.Setenv("BINDER_TEST_COMPILER_DIAGNOSTICS", fmt.Sprintf("%s:%d:4: invalid command result\n", path, cliCompileFirstReturn))
	goProxyMethodsWithInterfaceParams = map[string]bool{}

	excluded, err := verifyAndExclude(output)
	requireCLIFailedCompileInventory(t, excluded, err, genDir)

	require.NoError(t, os.MkdirAll(filepath.Dir(path), cliFixtureDirMode))
	require.NoError(t, os.WriteFile(path, []byte(cliCompileCommands), cliFixtureFileMode))
	broken := filepath.Join(genDir, "unreadable", "commands.go")
	require.NoError(t, os.MkdirAll(filepath.Dir(broken), cliFixtureDirMode))
	require.NoError(t, os.Symlink("absent", broken))

	excluded, err = verifyAndExclude(output)
	requireCLIFailedCompileInventory(t, excluded, err, broken)
}

// requireCLIFailedCompileInventory checks both the compiler's exit and scoped filesystem causes.
//
// Example: the failed command build remains identifiable when its generated tree can't be walked.
func requireCLIFailedCompileInventory(
	t *testing.T,
	excluded int,
	err error,
	path string,
) {
	t.Helper()
	var buildErr *exec.ExitError
	require.ErrorAs(t, err, &buildErr)
	require.Equal(t, 17, buildErr.ExitCode())
	require.ErrorIs(t, err, os.ErrNotExist)
	var pathErr *os.PathError
	require.ErrorAs(t, err, &pathErr)
	require.Equal(t, path, pathErr.Path)
	require.Zero(t, excluded)
	require.Empty(t, goProxyMethodsWithInterfaceParams)
}
