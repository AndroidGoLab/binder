package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRunReportsSmokeTestWriteFailure preserves output errors after proxy generation.
//
// Example: reject a smoke_test.go path occupied by a directory.
func TestRunReportsSmokeTestWriteFailure(t *testing.T) {
	t.Parallel()

	specs := t.TempDir()
	const source = `package: fuzztest
go_package: fuzztest
interfaces:
    - name: ITestService
      descriptor: fuzztest.ITestService
      methods:
        - name: repeatData
          transaction_code_offset: 0
          params:
            - name: token
              type:
                name: boolean
          return_type:
            name: boolean
`
	require.NoError(t, os.WriteFile(filepath.Join(specs, "spec.yaml"), []byte(source), 0o644))

	output := t.TempDir()
	smokePath := filepath.Join(output, "fuzztest", "smoke_test.go")
	require.NoError(t, os.MkdirAll(smokePath, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(smokePath, "keep"), []byte("owned"), 0o644))
	err := run(specs, output, "", true, "", 36)
	require.Error(t, err)
	require.ErrorIs(t, err, syscall.EISDIR)
	var pathErr *os.PathError
	require.True(t, errors.As(err, &pathErr))
	require.Equal(t, smokePath, pathErr.Path)
	_, err = os.Stat(filepath.Join(output, "fuzztest", "itestservice.go"))
	require.NoError(t, err)

	cleanOutput := t.TempDir()
	require.NoError(t, run(specs, cleanOutput, "", true, "", 36))
	info, err := os.Stat(filepath.Join(cleanOutput, "fuzztest", "smoke_test.go"))
	require.NoError(t, err)
	require.False(t, info.IsDir())
}
