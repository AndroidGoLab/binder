package spec

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestTypeBindingRoundTrip preserves source spelling and each identity state.
//
// Example: an unresolved import remains distinct from a legacy reference.
func TestTypeBindingRoundTrip(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		"name: Item\n",
		"name: Item\nbinding:\n  canonical: first.Outer.Item\n  package: first\n  type: Outer.Item\n",
		"name: Item\nbinding:\n  unresolved: true\n",
	} {
		var before TypeRef
		require.NoError(t, yaml.Unmarshal([]byte(input), &before))
		data, err := yaml.Marshal(before)
		require.NoError(t, err)
		var after TypeRef
		require.NoError(t, yaml.Unmarshal(data, &after))
		require.Equal(t, before, after)
		require.Equal(t, "Item", after.Name)
	}
}

// TestTypeBindingRejectsInvalidStates rejects contradictory or incomplete bindings.
//
// Example: an unresolved reference cannot also have a canonical name.
func TestTypeBindingRejectsInvalidStates(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		"name: Item\nbinding: {}\n",
		"name: Item\nbinding: {canonical: first.Item, unresolved: true}\n",
		"name: Item\nbinding: {canonical: first.Item, package: first}\n",
		"name: Item\nbinding: {canonical: first.Item, package: second, type: Item}\n",
		"name: Item\nbinding: null\n",
		"name: Item\nbinding: {canonical: Item}\n",
	} {
		var ref TypeRef
		require.Error(t, yaml.Unmarshal([]byte(input), &ref), input)
	}
}

// TestTypeBindingRejectsInvalidOutput prevents writing contradictory state.
//
// Example: an unresolved reference cannot carry a canonical name.
func TestTypeBindingRejectsInvalidOutput(t *testing.T) {
	t.Parallel()
	ref := TypeRef{Name: "Item", Binding: &parser.TypeBinding{Canonical: "first.Item", Unresolved: true}}
	_, err := yaml.Marshal(ref)
	require.Error(t, err)
}

// TestEqualIdentity compares recursive bindings and rejects unknown identities.
//
// Example: imported and qualified spellings of the same type compare equal.
func TestEqualIdentity(t *testing.T) {
	t.Parallel()

	a := TypeRef{Name: "List", TypeArgs: []TypeRef{{Name: "Item", Binding: &parser.TypeBinding{Canonical: "first.Item"}}}}
	b := TypeRef{Name: "List", TypeArgs: []TypeRef{{Name: "first.Item", Binding: &parser.TypeBinding{Canonical: "first.Item"}}}}
	equal, err := a.EqualIdentity(b)
	require.NoError(t, err)
	require.True(t, equal)
	b.TypeArgs[0].Binding.Canonical = "second.Item"
	equal, err = a.EqualIdentity(b)
	require.NoError(t, err)
	require.False(t, equal)
	b.TypeArgs[0].Binding = &parser.TypeBinding{Unresolved: true}
	_, err = a.EqualIdentity(b)
	require.Error(t, err)
}

// TestEqualIdentityValidatesBindingsAndAliases rejects invalid bindings and normalizes builtins.
//
// Example: java.util.List and List have the same builtin identity.
func TestEqualIdentityValidatesBindingsAndAliases(t *testing.T) {
	t.Parallel()

	for _, binding := range []*parser.TypeBinding{
		{Canonical: "first.Item", Unresolved: true},
		{Canonical: "first.Item", Package: "first"},
		{Canonical: "first.Item", Package: "second", Type: "Item"},
	} {
		_, err := (TypeRef{Name: "Item", Binding: binding}).EqualIdentity(TypeRef{Name: "int"})
		require.Error(t, err)
	}
	for _, pair := range [][2]string{
		{"java.util.List", "List"},
		{"java.util.Map", "Map"},
		{"android.os.ParcelFileDescriptor", "ParcelFileDescriptor"},
	} {
		equal, err := (TypeRef{Name: pair[0]}).EqualIdentity(TypeRef{Name: pair[1]})
		require.NoError(t, err)
		require.True(t, equal)
	}
	equal, err := (TypeRef{Name: "List", Binding: &parser.TypeBinding{Canonical: "vendor.List"}}).EqualIdentity(TypeRef{Name: "List"})
	require.NoError(t, err)
	require.False(t, equal)
}