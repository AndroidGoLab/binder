package main

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestCorrectionVersionIdentityIgnoresSpelling compares canonical identities
// rather than treating an imported spelling change as a new parameter.
//
// Example: AttributionSource and android.content.AttributionSource are the same type.
func TestCorrectionVersionIdentityIgnoresSpelling(t *testing.T) {
	t.Parallel()
	binding := &parser.TypeBinding{Canonical: "android.content.AttributionSource", Package: "android.content", Type: "AttributionSource"}
	old := spec.MethodSpec{Params: []spec.ParamSpec{{Name: "source", Type: spec.TypeRef{Name: "AttributionSource", Binding: binding}}}}
	current := spec.MethodSpec{Params: []spec.ParamSpec{{Name: "source", Type: spec.TypeRef{Name: "android.content.AttributionSource", Binding: binding}}}}
	params, err := annotateVersionParams(old, current, 35, 36)
	require.NoError(t, err)
	require.Len(t, params, 1)
	require.Equal(t, 0, params[0].MinAPILevel)
	require.Equal(t, 0, params[0].MaxAPILevel)
	require.Equal(t, "android.content.AttributionSource", params[0].Type.Binding.Canonical)
}

// TestCorrectionVersionIdentityTracksTargetChange keeps historical variants
// when an unchanged spelling denotes different canonical types.
//
// Example: a changed Item import produces old and new API-bounded parameters.
func TestCorrectionVersionIdentityTracksTargetChange(t *testing.T) {
	t.Parallel()
	old := spec.MethodSpec{Params: []spec.ParamSpec{
		{Name: "item", Type: spec.TypeRef{Name: "Item", Binding: &parser.TypeBinding{Canonical: "first.Item", Package: "first", Type: "Item"}}},
		{Name: "oldOnly", Type: spec.TypeRef{Name: "int", Binding: &parser.TypeBinding{Canonical: "int"}}},
	}}
	current := spec.MethodSpec{Params: []spec.ParamSpec{
		{Name: "item", Type: spec.TypeRef{Name: "Item", Binding: &parser.TypeBinding{Canonical: "second.Item", Package: "second", Type: "Item"}}},
	}}
	params, err := annotateVersionParams(old, current, 35, 36)
	require.NoError(t, err)
	require.Len(t, params, 3)
	require.Equal(t, "first.Item", params[0].Type.Binding.Canonical)
	require.Equal(t, 35, params[0].MaxAPILevel)
	require.Equal(t, "second.Item", params[1].Type.Binding.Canonical)
	require.Equal(t, 36, params[1].MinAPILevel)
	require.Equal(t, "oldOnly", params[2].Name)
	require.Equal(t, 35, params[2].MaxAPILevel)
}
