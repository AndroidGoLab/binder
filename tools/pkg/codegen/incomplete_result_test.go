package codegen

import (
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestIncompleteResultHasProxyReturnProvenance checks that other positions retain the base sentinel.
//
// Example: a present out argument cannot be interpreted as a present return value.
func TestIncompleteResultHasProxyReturnProvenance(t *testing.T) {
	t.Parallel()
	mode := &parser.TypeSpecifier{Name: "Mode"}
	decl := &parser.InterfaceDecl{IntfName: "IMode", Methods: []*parser.MethodDecl{{
		MethodName: "get", ReturnType: mode,
		Params: []*parser.ParamDecl{
			{ParamName: "input", Type: mode, Direction: parser.DirectionIn},
			{ParamName: "output", Type: mode, Direction: parser.DirectionOut},
		},
	}}}
	src, err := GenerateInterface(decl, "example", "example.IMode", func(opts *GenOptions) {
		opts.IncompleteCodecs = map[string]bool{"Mode": true}
	})
	require.NoError(t, err)
	generated := string(src)
	require.Equal(t, 1, strings.Count(generated, "parcel.ErrIncompleteResult"))
	require.Contains(t, generated, `fmt.Errorf("Mode _result: %w", parcel.ErrIncompleteResult)`)
	require.Contains(t, generated, `fmt.Errorf("Mode output: %w", parcel.ErrIncompleteCodec)`)
	require.Contains(t, generated, `fmt.Errorf("Mode _arg_input: %w", parcel.ErrIncompleteCodec)`)
}
