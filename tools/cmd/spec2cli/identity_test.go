package main

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestReturnedTypeIdentity preserves the imported return type rather than its spelling.
//
// Example: an imported interface has a descriptor in another package.
func TestReturnedTypeIdentity(t *testing.T) {
	t.Parallel()

	identity, err := returnedTypeIdentity(spec.TypeRef{Name: "IFoo", Binding: &parser.TypeBinding{Canonical: "other.IFoo"}}, nil)
	require.NoError(t, err)
	require.Equal(t, "other.IFoo", identity)
	_, err = returnedTypeIdentity(spec.TypeRef{Name: "IFoo", Binding: &parser.TypeBinding{Unresolved: true}}, nil)
	require.Error(t, err)
	identity, err = returnedTypeIdentity(spec.TypeRef{Name: "IFoo"}, []string{"other.IFoo"})
	require.NoError(t, err)
	require.Equal(t, "other.IFoo", identity)
	_, err = returnedTypeIdentity(spec.TypeRef{Name: "IFoo"}, []string{"one.IFoo", "other.IFoo"})
	require.Error(t, err)
}

// TestTypeRefToTypeSpecifierPreservesSpelling keeps source names alongside identity.
//
// Example: an imported Item remains spelled Item inside List<Item>.
func TestTypeRefToTypeSpecifierPreservesSpelling(t *testing.T) {
	t.Parallel()

	ref := spec.TypeRef{
		Name: "java.util.List",
		Binding: &parser.TypeBinding{Canonical: "List"},
		TypeArgs: []spec.TypeRef{{
			Name: "Item",
			Binding: &parser.TypeBinding{Canonical: "other.Item", Package: "other", Type: "Item"},
		}},
	}
	got := typeRefToTypeSpecifier(ref)
	require.Equal(t, "java.util.List", got.Name)
	require.Equal(t, "List", got.Binding.Canonical)
	require.Len(t, got.TypeArgs, 1)
	require.Equal(t, "Item", got.TypeArgs[0].Name)
	require.Equal(t, "other.Item", got.TypeArgs[0].Binding.Canonical)
}

// TestCLIParcelableHolderRequiresSupportedBuiltin rejects only the builtin.
//
// Example: a vendor-defined ParcelableHolder remains an ordinary parcelable.
func TestCLIParcelableHolderRequiresSupportedBuiltin(t *testing.T) {
	t.Parallel()

	packages := map[string]*spec.PackageSpec{
		"vendor": {
			AIDLPackage: "vendor",
			Parcelables: []spec.ParcelableSpec{{Name: "ParcelableHolder"}},
		},
		"client": {
			AIDLPackage: "client",
			Parcelables: []spec.ParcelableSpec{{Name: "Container", Fields: []spec.FieldSpec{{
				Name: "value", Type: spec.TypeRef{Name: "ParcelableHolder", Binding: &parser.TypeBinding{Canonical: "ParcelableHolder"}},
			}}}},
		},
	}
	err := normalizeCLITypeBindings(packages)
	require.ErrorContains(t, err, "ParcelableHolder")
	require.ErrorContains(t, err, "unsupported")

	packages["client"].Parcelables[0].Fields[0].Type.Binding = &parser.TypeBinding{
		Canonical: "vendor.ParcelableHolder", Package: "vendor", Type: "ParcelableHolder",
	}
	require.NoError(t, normalizeCLITypeBindings(packages))
}
