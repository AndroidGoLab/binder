package codegen

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestAIDLTypeToGoUsesBoundIdentity avoids mistaking user types for builtins.
//
// Example: a vendor-defined List is not a Go slice.
func TestAIDLTypeToGoUsesBoundIdentity(t *testing.T) {
	t.Parallel()
	vendor := &parser.TypeSpecifier{Name: "List", Binding: &parser.TypeBinding{Canonical: "vendor.List", Package: "vendor", Type: "List"}}
	require.Equal(t, "List", AIDLTypeToGo(vendor))
	builtin := &parser.TypeSpecifier{Name: "java.util.List", Binding: &parser.TypeBinding{Canonical: "List"}, TypeArgs: []*parser.TypeSpecifier{{Name: "int", Binding: &parser.TypeBinding{Canonical: "int"}}}}
	require.Equal(t, "[]int32", AIDLTypeToGo(builtin))
}
