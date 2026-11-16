package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// makeGraphRecorderScript records the generator command selected by make.
//
// Example: the shared specs prerequisite records one aidl2spec invocation.
const makeGraphRecorderScript = "#!/bin/sh\nprintf '%s\\n' \"$2\" >> calls\n"

// TestMakeSharesSpecExtraction exercises the project's actual make dependency graph.
//
// Example: generate, cli, and readme share one AIDL and one Java extraction.
func TestMakeSharesSpecExtraction(t *testing.T) {
	t.Parallel()
	cwd, err := os.Getwd()
	require.NoError(t, err)
	makefile := filepath.Join(cwd, "..", "..", "..", "Makefile")
	root := t.TempDir()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "go"), []byte(makeGraphRecorderScript), fixtureExecutableMode))
	cmd := exec.Command("make", "-f", makefile, "-j1", "generate", "cli", "readme")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	calls, err := os.ReadFile(filepath.Join(root, "calls"))
	require.NoError(t, err)
	counts := make(map[string]int)
	for _, call := range strings.Fields(string(calls)) {
		counts[call]++
	}
	assert.Equal(t, 1, counts["./tools/cmd/aidl2spec"])
	assert.Equal(t, 1, counts["./tools/cmd/java2spec"])
	assert.Equal(t, 1, counts["./tools/cmd/spec2go"])
	assert.Equal(t, 1, counts["./tools/cmd/spec2cli"])
	assert.Equal(t, 1, counts["./tools/cmd/spec2readme"])
}
