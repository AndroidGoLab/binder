package codegen

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/stretchr/testify/require"
)

// TestRawFileDescriptorBindingUsesRawWireType preserves builtin wire semantics.
//
// Example: FileDescriptor is an int32 raw FD, not a ParcelFileDescriptor.
func TestRawFileDescriptorBindingUsesRawWireType(t *testing.T) {
	t.Parallel()
	ref := &parser.TypeSpecifier{Name: "FileDescriptor", Binding: &parser.TypeBinding{Canonical: "FileDescriptor"}}
	require.Equal(t, "int32", AIDLTypeToGo(ref))
	require.Equal(t, "_data.WriteFileDescriptor(%s)", MarshalForType(ref).WriteExpr)
	require.Equal(t, "Ljava/io/FileDescriptor;", AIDLTypeToDexDescriptor(ref, nil, ""))
	vendor := &parser.TypeSpecifier{Name: "FileDescriptor", Binding: &parser.TypeBinding{Canonical: "vendor.FileDescriptor", Package: "vendor", Type: "FileDescriptor"}}
	registry := resolver.NewTypeRegistry()
	registry.RegisterInPackage("vendor.FileDescriptor", "vendor", &parser.ParcelableDecl{ParcName: "FileDescriptor"})
	require.NotEqual(t, MarshalForType(ref).WriteExpr, MarshalForTypeWithRegistry(vendor, registry).WriteExpr)
}
