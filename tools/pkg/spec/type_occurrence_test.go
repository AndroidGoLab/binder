package spec

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestEqualOccurrenceDistinguishesWireShape compares shape without changing identity.
//
// Example: List<Item[]> and List<Item> have the same identities but different shapes.
func TestEqualOccurrenceDistinguishesWireShape(t *testing.T) {
	t.Parallel()
	item := TypeRef{Name: "Item", Binding: &parser.TypeBinding{Canonical: "first.Item", Package: "first", Type: "Item"}}
	qualified := TypeRef{Name: "first.Item", Binding: item.Binding}
	array := qualified
	array.IsArray = true
	fixed := array
	fixed.FixedSize = "4"
	list := TypeRef{Name: "List", Binding: &parser.TypeBinding{Canonical: "List"}, TypeArgs: []TypeRef{item}}
	listArray := TypeRef{Name: "List", Binding: list.Binding, TypeArgs: []TypeRef{array}}
	for _, tc := range []struct {
		left, right TypeRef
		equal bool
	}{
		{item, qualified, true},
		{item, array, false},
		{array, fixed, false},
		{list, listArray, false},
	} {
		got, err := tc.left.EqualOccurrence(tc.right)
		require.NoError(t, err)
		require.Equal(t, tc.equal, got)
	}
	identityEqual, err := item.EqualIdentity(array)
	require.NoError(t, err)
	require.True(t, identityEqual)
}

// TestEqualOccurrenceRejectsUnresolvedIdentity avoids fabricated version comparisons.
//
// Example: an unresolved array cannot be considered a known old signature.
func TestEqualOccurrenceRejectsUnresolvedIdentity(t *testing.T) {
	t.Parallel()
	unknown := TypeRef{Name: "Item", IsArray: true, Binding: &parser.TypeBinding{Unresolved: true}}
	_, err := unknown.EqualOccurrence(unknown)
	require.Error(t, err)
}

// TestEqualOccurrenceChecksEveryArgument preserves nested identity and dimensions.
//
// Example: a mismatch in the second Map argument is not hidden by its key.
func TestEqualOccurrenceChecksEveryArgument(t *testing.T) {
	t.Parallel()
	base := TypeRef{Name: "Map", TypeArgs: []TypeRef{
		{Name: "String"},
		{Name: "List", TypeArgs: []TypeRef{{Name: "int", IsArray: true, FixedSize: "4"}}},
	}}
	same := TypeRef{Name: "Map", TypeArgs: []TypeRef{
		{Name: "String"},
		{Name: "List", TypeArgs: []TypeRef{{Name: "int", IsArray: true, FixedSize: "4"}}},
	}}
	equal, err := base.EqualOccurrence(same)
	require.NoError(t, err)
	require.True(t, equal)
	same.TypeArgs[1].TypeArgs[0].FixedSize = "6"
	equal, err = base.EqualOccurrence(same)
	require.NoError(t, err)
	require.False(t, equal)
	same.TypeArgs[1].TypeArgs[0] = TypeRef{Name: "long", IsArray: true, FixedSize: "4"}
	equal, err = base.EqualOccurrence(same)
	require.NoError(t, err)
	require.False(t, equal)
}
