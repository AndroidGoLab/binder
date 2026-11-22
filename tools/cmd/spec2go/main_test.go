package main

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	// smokeFixtureFileMode permits reading smoke-generation fixture files.
	//
	// Example: the input spec uses this mode.
	smokeFixtureFileMode = 0o644
	// smokeFixtureDirMode permits traversal of a smoke-generation fixture.
	//
	// Example: the colliding smoke path uses this mode.
	smokeFixtureDirMode = 0o755
	// smokeFixtureAPI identifies the API used to generate smoke fixtures.
	//
	// Example: transaction metadata uses this default target.
	smokeFixtureAPI = 36
	// smokeFailureSpec provides a service whose smoke test can be generated.
	//
	// Example: the fixture exercises both successful and failed smoke output.
	smokeFailureSpec = `package: fuzztest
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
)

// TestRunReportsSmokeTestWriteFailure preserves output errors after proxy generation.
//
// Example: reject a smoke_test.go path occupied by a directory.
func TestRunReportsSmokeTestWriteFailure(t *testing.T) {
	t.Parallel()

	specs := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(specs, "spec.yaml"), []byte(smokeFailureSpec), smokeFixtureFileMode))

	output := t.TempDir()
	smokePath := filepath.Join(output, "fuzztest", "smoke_test.go")
	require.NoError(t, os.MkdirAll(smokePath, smokeFixtureDirMode))
	require.NoError(t, os.WriteFile(filepath.Join(smokePath, "keep"), []byte("owned"), smokeFixtureFileMode))
	err := run(specs, output, "", true, "", smokeFixtureAPI)
	require.Error(t, err)
	require.ErrorIs(t, err, syscall.EISDIR)
	var pathErr *os.PathError
	require.True(t, errors.As(err, &pathErr))
	require.Equal(t, smokePath, pathErr.Path)
	_, err = os.Stat(filepath.Join(output, "fuzztest", "itestservice.go"))
	require.NoError(t, err)

	cleanOutput := t.TempDir()
	require.NoError(t, run(specs, cleanOutput, "", true, "", smokeFixtureAPI))
	info, err := os.Stat(filepath.Join(cleanOutput, "fuzztest", "smoke_test.go"))
	require.NoError(t, err)
	require.False(t, info.IsDir())
}

// TestRepeatedCharSequenceSpecGeneration preserves the supported Java wire projection.
//
// Example: a ClipData-style item retains its text reader and writer.
func TestRepeatedCharSequenceSpecGeneration(t *testing.T) {
	t.Parallel()
	specs := t.TempDir()
	fixture := `package: example
go_package: example
parcelables:
  - name: ClipData
    java_wire_format:
      - name: Items
        write_method: repeated
        elements:
          - name: Text
            write_method: char_sequence
            delegate_type: TextUtils
          - name: Intent
            write_method: typed_object
`
	require.NoError(t, os.WriteFile(filepath.Join(specs, "spec.yaml"), []byte(fixture), 0o644))
	output := t.TempDir()
	require.NoError(t, run(specs, output, "", false, "", 36))
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(output, "example", "clipdata.go"), nil, 0)
	require.NoError(t, err)
	calls := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
			calls[selector.Sel.Name] = true
		}
		return true
	})
	require.True(t, calls["WritePlainCharSequence"])
	require.True(t, calls["ReadPlainCharSequence"])
}

// TestRepeatedIdentityProjectionReportsError prevents losing a nested type identity.
//
// Example: a repeated delegate with an explicit type cannot be emitted as opaque.
func TestRepeatedIdentityProjectionReportsError(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"delegate", "typed_object"} {
		t.Run(method, func(t *testing.T) {
			specs := t.TempDir()
			fixture := `package: example
go_package: example
parcelables:
  - name: Holder
    java_wire_format:
      - name: Items
        write_method: repeated
        elements:
          - name: Value
            write_method: ` + method + `
            delegate_type: example.Value
`
			require.NoError(t, os.WriteFile(filepath.Join(specs, "spec.yaml"), []byte(fixture), 0o644))
			err := run(specs, t.TempDir(), "", false, "", 36)
			require.Error(t, err)
			require.True(t, strings.Contains(err.Error(), "Holder") && strings.Contains(err.Error(), "Items") && strings.Contains(err.Error(), "Value"))
		})
	}
}

// TestRepeatedTypedObjectKnownIdentityReportsError rejects an opaque projection.
//
// Example: a known parcelable named Value cannot be silently written as null.
func TestRepeatedTypedObjectKnownIdentityReportsError(t *testing.T) {
	t.Parallel()
	specs := t.TempDir()
	fixture := `package: example
go_package: example
parcelables:
  - name: Value
    java_wire_format:
      - name: Number
        write_method: int32
  - name: Holder
    java_wire_format:
      - name: Items
        write_method: repeated
        elements:
          - name: Value
            write_method: typed_object
`
	require.NoError(t, os.WriteFile(filepath.Join(specs, "spec.yaml"), []byte(fixture), 0o644))
	err := run(specs, t.TempDir(), "", false, "", 36)
	require.Error(t, err)
	require.Contains(t, err.Error(), "Items")
	require.Contains(t, err.Error(), "Value")
}

// TestCompleteClipItemRequiresTypedProjection rejects loss of an available codec.
//
// Example: a complete ClipData Intent cannot be silently written as null.
func TestCompleteClipItemRequiresTypedProjection(t *testing.T) {
	t.Parallel()
	specs := t.TempDir()
	const fixture = `package: android.content
go_package: android/content
parcelables:
  - name: Intent
    java_wire_format:
      - name: Number
        write_method: int32
  - name: ClipData
    java_wire_format:
      - name: Items
        write_method: repeated
        elements:
          - name: Intent
            write_method: typed_object
`
	for _, tc := range []struct {
		extra string
		ready bool
	}{
		{"", false},
		{"    confined_java_codec: true\n", true},
		{"    confined_java_codec: true\n    java_wire_notes: [unproved initializer]\n", false},
	} {
		src := strings.Replace(fixture, "  - name: Intent\n", "  - name: Intent\n"+tc.extra, 1)
		require.NoError(t, os.WriteFile(filepath.Join(specs, "spec.yaml"), []byte(src), 0o644))
		err := run(specs, t.TempDir(), "", false, "", 36)
		if tc.ready {
			require.ErrorContains(t, err, "repeated field Items element Intent")
		} else {
			require.NoError(t, err)
		}
	}
}
