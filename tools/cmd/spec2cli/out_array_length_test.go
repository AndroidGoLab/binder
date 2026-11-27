package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestOutArrayLengthFlag checks that an out array is sized by a
// --<name>-length flag, since its length is the requested element count.
func TestOutArrayLengthFlag(t *testing.T) {
	iface := &interfaceInfo{Descriptor: "endpoint.IStates", ImportPath: "example.org/outfixture/endpoint", ProxyConstructor: "NewStatesProxy"}
	gc := &genContext{iface: iface, ifaceAlias: "endpoint", importAliases: map[string]string{iface.ImportPath: "endpoint"}, aliasCounts: map[string]int{"endpoint": 1}}
	var src bytes.Buffer
	writeMethodCmd(&src, iface, "endpoint", methodInfo{Name: "GetStates", Params: []paramInfo{
		{Name: "states", Type: "[]int32", IsOut: true, IsDestination: true},
	}}, gc)
	out := src.String()
	require.Contains(t, out, `cmd.Flags().Int32("states-length", 0,`)
	require.Contains(t, out, `if _n, _ := cmd.Flags().GetInt32("states-length"); _n > 0 {`)
	require.Contains(t, out, "flagStates = make([]int32, _n)")
	require.Contains(t, out, "&flagStates")
}
