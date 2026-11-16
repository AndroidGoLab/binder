package resolver

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestStrictBuiltinImportsResolveWithoutFiles distinguishes imports from type aliases.
//
// Example: importing android.os.IBinder still binds the token IBinder.
func TestStrictBuiltinImportsResolveWithoutFiles(t *testing.T) {
	t.Parallel()
	for _, skip := range []bool{false, true} {
		r := New(nil)
		r.SetSkipUnresolved(skip)
		doc, err := parser.Parse("client.aidl", []byte(`package client; import android.os.IInterface; import android.os.IBinder; import android.os.Parcelable; import android.os.Parcel; import android.content.Context; import java.lang.String; import java.lang.CharSequence; import java.util.List; import java.util.Map; import android.os.ParcelFileDescriptor; interface ITest { void send(in IBinder binder, in CharSequence text, in java.util.List<android.os.ParcelFileDescriptor> descriptors); }`))
		require.NoError(t, err)
		require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
		require.NoError(t, r.BindTypes())
		params := doc.Definitions[0].(*parser.InterfaceDecl).Methods[0].Params
		require.Equal(t, "IBinder", params[0].Type.Binding.Canonical)
		require.Equal(t, "CharSequence", params[1].Type.Binding.Canonical)
		require.Equal(t, "List", params[2].Type.Binding.Canonical)
		require.Equal(t, "ParcelFileDescriptor", params[2].Type.TypeArgs[0].Binding.Canonical)
	}
}

// TestStrictUnknownImportStillFails avoids widening the ignored import list.
//
// Example: a vendor IBinder import requires an actual declaration.
func TestStrictUnknownImportStillFails(t *testing.T) {
	t.Parallel()
	r := New(nil)
	doc, err := parser.Parse("client.aidl", []byte(`package client; import vendor.IBinder; interface ITest { void send(in IBinder value); }`))
	require.NoError(t, err)
	require.ErrorContains(t, r.ResolveDocument(doc, "client.aidl"), "vendor.IBinder")
}

// TestQualifiedBuiltinSpellingRequiresContext avoids inventing a type alias.
//
// Example: android.os.IBinder without a definition remains unavailable.
func TestQualifiedBuiltinSpellingRequiresContext(t *testing.T) {
	t.Parallel()
	r := New(nil)
	doc, err := parser.Parse("client.aidl", []byte(`package client; interface ITest { void send(in android.os.IBinder binder); }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
	require.NoError(t, r.BindTypes())
	ref := doc.Definitions[0].(*parser.InterfaceDecl).Methods[0].Params[0].Type
	require.True(t, ref.Binding.Unresolved)
	require.Empty(t, ref.Binding.Canonical)
}

// TestQualifiedBuiltinSpellingUsesExactDefinition preserves supplied context.
//
// Example: a registered android.os.IBinder interface is not a builtin alias.
func TestQualifiedBuiltinSpellingUsesExactDefinition(t *testing.T) {
	t.Parallel()
	r := New(nil)
	doc, err := parser.Parse("client.aidl", []byte(`package client; interface ITest { void send(in android.os.IBinder binder); }`))
	require.NoError(t, err)
	target, err := parser.Parse("binder.aidl", []byte(`package android.os; interface IBinder { void transact(); }`))
	require.NoError(t, err)
	require.NoError(t, r.ResolveDocument(doc, "client.aidl"))
	require.NoError(t, r.ResolveDocument(target, "binder.aidl"))
	require.NoError(t, r.BindTypes())
	ref := doc.Definitions[0].(*parser.InterfaceDecl).Methods[0].Params[0].Type
	require.Equal(t, "android.os.IBinder", ref.Binding.Canonical)
	require.Equal(t, "android.os", ref.Binding.Package)
}
