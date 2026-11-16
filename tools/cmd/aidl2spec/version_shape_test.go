package main

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestVersionParamsRetainDistinctOccurrenceShapes preserves both API variants.
//
// Example: an int parameter changing to int[] retains its old and new bounds.
func TestVersionParamsRetainDistinctOccurrenceShapes(t *testing.T) {
	t.Parallel()
	old := spec.MethodSpec{Params: []spec.ParamSpec{{Name: "value", Type: spec.TypeRef{Name: "int"}}}}
	current := spec.MethodSpec{Params: []spec.ParamSpec{{Name: "value", Type: spec.TypeRef{Name: "int", IsArray: true}}}}
	changed, err := compareVersionParams(old.Params, current.Params)
	require.NoError(t, err)
	require.True(t, changed)
	params, err := annotateVersionParams(old, current, 35, 36)
	require.NoError(t, err)
	require.Len(t, params, 2)
	require.False(t, params[0].Type.IsArray)
	require.Equal(t, 35, params[0].MaxAPILevel)
	require.True(t, params[1].Type.IsArray)
	require.Equal(t, 36, params[1].MinAPILevel)
}

// TestVersionParamsRetainNestedAndFixedShapes preserves complete old and new records.
//
// Example: List<int[]> and List<int[4]> remain independently versioned.
func TestVersionParamsRetainNestedAndFixedShapes(t *testing.T) {
	t.Parallel()
	oldType := spec.TypeRef{Name: "List", TypeArgs: []spec.TypeRef{{Name: "int", IsArray: true}}}
	newType := spec.TypeRef{Name: "List", TypeArgs: []spec.TypeRef{{Name: "int", IsArray: true, FixedSize: "4"}}}
	oldParam := spec.ParamSpec{Name: "items", Type: oldType, Direction: spec.DirectionIn, Annotations: []string{"old"}}
	newParam := spec.ParamSpec{Name: "items", Type: newType, Direction: spec.DirectionOut, Annotations: []string{"new"}}
	old := spec.MethodSpec{Params: []spec.ParamSpec{oldParam}}
	current := spec.MethodSpec{Params: []spec.ParamSpec{newParam}}
	changed, err := compareVersionParams(old.Params, current.Params)
	require.NoError(t, err)
	require.True(t, changed)
	params, err := annotateVersionParams(old, current, 35, 36)
	require.NoError(t, err)
	oldParam.MaxAPILevel = 35
	newParam.MinAPILevel = 36
	require.Equal(t, []spec.ParamSpec{oldParam, newParam}, params)
}
