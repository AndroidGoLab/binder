package bootstrap

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestNativeFlagGateUsesGoQuotedGrammar keeps benign flags and actual flag boundaries.
//
// Example: shell escaping is not substituted for Go's quote-at-field-start syntax.
func TestNativeFlagGateUsesGoQuotedGrammar(t *testing.T) {
	t.Parallel()
	for _, flags := range []string{"", "-mod=mod", "'-tags=one two' -ldflags=-w", "-toolexec=./wrapper -exec=./runner -work -n", "--tags=value"} {
		require.NoError(t, ValidateNativeGoFlags(flags), flags)
	}
	for _, flags := range []string{"-overlay=file", "'--modfile=other.mod'", "-C=elsewhere", "-tags=x ---overlay=x", "-=value", "--=value", "plain", "'unterminated"} {
		require.Error(t, ValidateNativeGoFlags(flags), flags)
	}
}

// TestRawGoFieldFramePreservesBytes checks the real two-field protocol framing.
//
// Example: one native value with embedded/trailing newline keeps every value byte.
func TestRawGoFieldFramePreservesBytes(t *testing.T) {
	t.Parallel()
	value := []byte{'a', '\n', 0xff, '\n'}
	framed := append(append([]byte(nil), value...), '\n', '\n')
	got, err := decodeNativeGoField(framed)
	require.NoError(t, err)
	require.Equal(t, string(value), got)
	_, err = decodeNativeGoField([]byte("missing framing\n"))
	require.Error(t, err)
}

// TestNativeModuleContextUsesIdentity accepts aliases without literal-path guessing.
//
// Example: same actual go.mod through a relative alias is not another module.
func TestNativeModuleContextUsesIdentity(t *testing.T) {
	t.Parallel()
	root := modeFixtureRoot(t)
	require.NoError(t, root.WriteFile("go.mod", []byte("module example.invalid/fixture\n"), 0600))
	alias := filepath.Join(root.Name(), "alias.mod")
	require.NoError(t, os.Symlink("go.mod", alias))
	metadata := EffectiveNativeGo{GOMOD:alias, GOWORK:"off"}
	require.NoError(t, ValidateNativeModuleContext(metadata, root))
	metadata.GOWORK = filepath.Join(root.Name(), "go.work")
	require.Error(t, ValidateNativeModuleContext(metadata, root))
	metadata.GOWORK = "off"
	metadata.GOMOD = os.DevNull
	require.Error(t, ValidateNativeModuleContext(metadata, root))
}

// TestNativeReplacementGateUsesRawResolvedDirectories checks actual module record data.
//
// Example: an internal newline/nonUTF8 directory survives NUL framing without JSON.
func TestNativeReplacementGateUsesRawResolvedDirectories(t *testing.T) {
	t.Parallel()
	root := modeFixtureRoot(t)
	directory := "local\n"+string([]byte{0xff})
	require.NoError(t, root.Mkdir(directory, 0700))
	inside := filepath.Join(root.Name(), directory)
	internal := []byte("example.invalid/one\x00./local\x00\x00"+inside+"\x00\n")
	require.NoError(t, ValidateNativeReplacements(root, internal))
	versioned := []byte("example.invalid/one\x00example.invalid/replacement\x00v1.2.3\x00/module/cache\x00\n")
	require.NoError(t, ValidateNativeReplacements(root, versioned))
	noReplace := []byte("example.invalid/one\x00\x00\x00\x00\n")
	require.NoError(t, ValidateNativeReplacements(root, noReplace))
	outside := modeFixtureRoot(t)
	external := []byte("example.invalid/one\x00../outside\x00\x00"+outside.Name()+"\x00\n")
	require.Error(t, ValidateNativeReplacements(root, external))
	require.NoError(t, root.Symlink(outside.Name(), "escape"))
	escaped := []byte("example.invalid/one\x00./escape\x00\x00"+filepath.Join(root.Name(), "escape")+"\x00\n")
	require.Error(t, ValidateNativeReplacements(root, escaped))
	require.Error(t, ValidateNativeReplacements(root, []byte("truncated\x00record")))
}
