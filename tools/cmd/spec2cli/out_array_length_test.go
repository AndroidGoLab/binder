package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

// TestOutArrayLengthFlag checks that an out array is sized by a
// --<name>-length flag passed as the proxy's length input, that an out
// List takes no length, and that both come back as results.
func TestOutArrayLengthFlag(t *testing.T) {
	iface := &interfaceInfo{Descriptor: "endpoint.IStates", ImportPath: "example.org/outfixture/endpoint", ProxyConstructor: "NewStatesProxy"}
	gc := &genContext{iface: iface, ifaceAlias: "endpoint", importAliases: map[string]string{iface.ImportPath: "endpoint"}, aliasCounts: map[string]int{"endpoint": 1}}

	var src bytes.Buffer
	writeMethodCmd(&src, iface, "endpoint", methodInfo{Name: "GetStates", Params: []paramInfo{
		{Name: "states", Type: "[]int32", Ref: &spec.TypeRef{Name: "int", IsArray: true}, IsOut: true, IsDestination: true},
	}}, gc)
	out := src.String()
	require.Contains(t, out, `cmd.Flags().Int32("states-length", 0,`)
	require.Contains(t, out, `flagStatesLen, _ := cmd.Flags().GetInt32("states-length")`)
	require.Contains(t, out, "flagStates, err = svcProxy.GetStates(ctx, int(flagStatesLen))")

	src.Reset()
	writeMethodCmd(&src, iface, "endpoint", methodInfo{Name: "GetItems", Params: []paramInfo{
		{Name: "items", Type: "[]int32", Ref: &spec.TypeRef{Name: "List", TypeArgs: []spec.TypeRef{{Name: "Integer"}}}, IsOut: true, IsDestination: true},
	}}, gc)
	out = src.String()
	require.NotContains(t, out, "items-length")
	require.Contains(t, out, "flagItems, err = svcProxy.GetItems(ctx)")
}
