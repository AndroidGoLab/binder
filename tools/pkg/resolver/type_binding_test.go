package resolver

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestBindDocumentTypes preserves lexical and imported identity separately from spelling.
//
// Example: a nested Item shadows an imported Item without changing its source name.
func TestBindDocumentTypes(t *testing.T) {
	t.Parallel()
	r := New(nil)
	r.SetSkipUnresolved(true)
	doc, err := parser.Parse("client.aidl", []byte(`package client; import first.Item; interface ITest { parcelable Item { int value; } void send(in Item value, in List<first.Item> list, in IBinder binder); }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
	require.NoError(t, r.BindTypes())
	method := doc.Definitions[0].(*parser.InterfaceDecl).Methods[0]
	require.Equal(t, "Item", method.Params[0].Type.Name)
	require.Equal(t, "client.ITest.Item", method.Params[0].Type.Binding.Canonical)
	require.Equal(t, "List", method.Params[1].Type.Binding.Canonical)
	require.Equal(t, "first.Item", method.Params[1].Type.TypeArgs[0].Binding.Canonical)
	require.Equal(t, "IBinder", method.Params[2].Type.Binding.Canonical)
}

// TestBindTypesRejectsConflictingImports prevents arbitrary resolution.
//
// Example: two imports named Item cannot choose a target by map order.
func TestBindTypesRejectsConflictingImports(t *testing.T) {
	t.Parallel()
	r := New(nil)
	r.SetSkipUnresolved(true)
	doc, err := parser.Parse("client.aidl", []byte(`package client; import first.Item; import second.Item; interface ITest { void send(in Item value); }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
	require.ErrorContains(t, r.BindTypes(), "Item")
}

// TestBindMissingImportKeepsIdentity avoids binding an unrelated loaded type.
//
// Example: an unavailable first.Item remains distinct from second.Item.
func TestBindMissingImportKeepsIdentity(t *testing.T) {
	t.Parallel()
	r := New(nil)
	r.SetSkipUnresolved(true)
	client, err := parser.Parse("client.aidl", []byte(`package client; import first.Item; import first.Item; interface ITest { void send(in Item value, in Missing other); }`))
	require.NoError(t, err)
	rival, err := parser.Parse("rival.aidl", []byte(`package second; parcelable Item { int value; }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(client, "client.aidl"))
	require.NoError(t, r.ResolveDocument(rival, "rival.aidl"))
	require.NoError(t, r.BindTypes())
	method := client.Definitions[0].(*parser.InterfaceDecl).Methods[0]
	require.Equal(t, "first.Item", method.Params[0].Type.Binding.Canonical)
	require.Empty(t, method.Params[0].Type.Binding.Package)
	require.True(t, method.Params[1].Type.Binding.Unresolved)
}

// TestBindMissingNestedTypeDoesNotFallThrough preserves lexical precedence.
//
// Example: Outer.Missing cannot resolve through an unrelated imported Outer.
func TestBindMissingNestedTypeDoesNotFallThrough(t *testing.T) {
	t.Parallel()
	r := New(nil)
	r.SetSkipUnresolved(true)
	doc, err := parser.Parse("client.aidl", []byte(`package client; import first.Outer; interface ITest { parcelable Outer { int value; } void send(in Outer.Missing value); }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
	require.NoError(t, r.BindTypes())
	ref := doc.Definitions[0].(*parser.InterfaceDecl).Methods[0].Params[0].Type
	require.Equal(t, "Outer.Missing", ref.Name)
	require.True(t, ref.Binding.Unresolved)
	require.Empty(t, ref.Binding.Canonical)
}

// TestBindNestedSelfReferencePreservesEnclosingType keeps the lexical boundary.
//
// Example: Outer.Node contains a Node field referring to itself.
func TestBindNestedSelfReferencePreservesEnclosingType(t *testing.T) {
	t.Parallel()
	r := New(nil)
	doc, err := parser.Parse("outer.aidl", []byte(`package Vendor.Pkg; parcelable outer { parcelable Node { Node next; } }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "outer.aidl"))
	require.NoError(t, r.BindTypes())
	outer := doc.Definitions[0].(*parser.ParcelableDecl)
	node := outer.NestedTypes[0].(*parser.ParcelableDecl)
	binding := node.Fields[0].Type.Binding
	require.Equal(t, "Vendor.Pkg.outer.Node", binding.Canonical)
	require.Equal(t, "Vendor.Pkg", binding.Package)
	require.Equal(t, "outer.Node", binding.Type)
}

// TestBindImportedTypePrecedesSamePackage checks document-level precedence.
//
// Example: importing first.Item wins over a separately registered client.Item.
func TestBindImportedTypePrecedesSamePackage(t *testing.T) {
	t.Parallel()
	r := New(nil)
	r.SetSkipUnresolved(true)
	client, err := parser.Parse("client.aidl", []byte(`package client; import first.Item; interface ITest { void send(in Item value); }`))
	require.NoError(t, err)
	local, err := parser.Parse("item.aidl", []byte(`package client; parcelable Item { int value; }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(client, "client.aidl"))
	require.NoError(t, r.ResolveDocument(local, "item.aidl"))
	require.NoError(t, r.BindTypes())
	ref := client.Definitions[0].(*parser.InterfaceDecl).Methods[0].Params[0].Type
	require.Equal(t, "first.Item", ref.Binding.Canonical)
}

// TestBindFileDescriptorBuiltinDoesNotCaptureVendorType checks raw-FD identity.
//
// Example: FileDescriptor is builtin while vendor.FileDescriptor is a user type.
func TestBindFileDescriptorBuiltinDoesNotCaptureVendorType(t *testing.T) {
	t.Parallel()
	r := New(nil)
	doc, err := parser.Parse("client.aidl", []byte(`package client; interface ITest { void send(in FileDescriptor fd, in vendor.FileDescriptor other); }`))
	require.NoError(t, err)
	vendor, err := parser.Parse("vendor.aidl", []byte(`package vendor; parcelable FileDescriptor { int value; }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
	require.NoError(t, r.ResolveDocument(vendor, "vendor.aidl"))
	require.NoError(t, r.BindTypes())
	params := doc.Definitions[0].(*parser.InterfaceDecl).Methods[0].Params
	require.Equal(t, "FileDescriptor", params[0].Type.Binding.Canonical)
	require.Equal(t, "vendor.FileDescriptor", params[1].Type.Binding.Canonical)
	require.NotEqual(t, params[0].Type.Binding.Canonical, params[1].Type.Binding.Canonical)
}

// TestBindParcelableHolderBuiltin preserves its identity without fabricating a definition.
//
// Example: vendor.ParcelableHolder remains a separate user type.
func TestBindParcelableHolderBuiltin(t *testing.T) {
	t.Parallel()
	r := New(nil)
	doc, err := parser.Parse("client.aidl", []byte(`package client; interface ITest { void send(in ParcelableHolder value, in vendor.ParcelableHolder other); }`))
	require.NoError(t, err)
	vendor, err := parser.Parse("vendor.aidl", []byte(`package vendor; parcelable ParcelableHolder { int value; }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
	require.NoError(t, r.ResolveDocument(vendor, "vendor.aidl"))
	require.NoError(t, r.BindTypes())
	params := doc.Definitions[0].(*parser.InterfaceDecl).Methods[0].Params
	require.Equal(t, "ParcelableHolder", params[0].Type.Binding.Canonical)
	require.Equal(t, "vendor.ParcelableHolder", params[1].Type.Binding.Canonical)
}
