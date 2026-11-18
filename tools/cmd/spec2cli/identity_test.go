package main

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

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

// TestCLIParcelableHolderPositions checks where the builtin is supported.
//
// Example: a scalar parcelable field is valid; a method argument is not.
func TestCLIParcelableHolderPositions(t *testing.T) {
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
	require.NoError(t, normalizeCLITypeBindings(packages))
	client := packages["client"]
	field := &client.Parcelables[0].Fields[0]
	holder := field.Type

	field.Type.IsArray = true
	require.ErrorContains(t, normalizeCLITypeBindings(packages), "unsupported")

	field.Type = spec.TypeRef{Name: "List", TypeArgs: []spec.TypeRef{holder}}
	require.ErrorContains(t, normalizeCLITypeBindings(packages), "unsupported")

	field.Type = holder
	client.Unions = []spec.UnionSpec{{Name: "Choice", Fields: []spec.FieldSpec{{Name: "value", Type: holder}}}}
	require.ErrorContains(t, normalizeCLITypeBindings(packages), "client.Choice.value")
	client.Unions = nil

	client.Interfaces = []spec.InterfaceSpec{{Name: "IService", Methods: []spec.MethodSpec{{
		Name: "send", Params: []spec.ParamSpec{{Name: "value", Type: holder}},
	}, {
		Name: "receive", ReturnType: holder,
	}}}}
	err := normalizeCLITypeBindings(packages)
	require.ErrorContains(t, err, "client.IService.send parameter value")
	require.ErrorContains(t, err, "client.IService.receive return")
	client.Interfaces = nil

	packages["client"].Parcelables[0].Fields[0].Type.Binding = &parser.TypeBinding{
		Canonical: "vendor.ParcelableHolder", Package: "vendor", Type: "ParcelableHolder",
	}
	require.NoError(t, normalizeCLITypeBindings(packages))
}
