//go:build linux

package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

func TestNativeMCPArgumentAdmissionBeforeDispatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool, arguments string
		want            *nativeLogcatRequest
		allow           bool
	}{
		{tool: "clear_logcat", allow: true},
		{tool: "clear_logcat", arguments: `,"arguments":{}`, allow: true},
		{tool: "clear_logcat", arguments: `,"arguments":null`},
		{tool: "clear_logcat", arguments: `,"arguments":[]`},
		{tool: "clear_logcat", arguments: `,"arguments":{"extra":1}`},
		{tool: "get_logcat", allow: true, want: &nativeLogcatRequest{Lines: defaultLogcatLines}},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":10.00e2,"tag":"A;[]"}`, allow: true, want: &nativeLogcatRequest{Lines: 1000, Tag: "A;[]"}},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":1,"tag":""}`, allow: true, want: &nativeLogcatRequest{Lines: 1}},
		{tool: "get_logcat", arguments: `,"arguments":null`},
		{tool: "get_logcat", arguments: `,"arguments":[]`},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":0}`},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":10001}`},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":1.5}`},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":1.00000000000000001}`},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":"1"}`},
		{tool: "get_logcat", arguments: `,"arguments":{"lines":null}`},
		{tool: "get_logcat", arguments: `,"arguments":{"tag":3}`},
		{tool: "get_logcat", arguments: `,"arguments":{"tag":null}`},
	} {
		t.Run(tc.tool+tc.arguments, func(t *testing.T) {
			s := newNativeMCPServer()
			called := 0
			s.AddTool(mcp.NewTool(tc.tool), func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				called++
				if tc.want != nil {
					got, err := parseLogcatArguments(req.GetRawArguments())
					require.NoError(t, err)
					require.Equal(t, *tc.want, got)
				}
				return mcp.NewToolResultText("inert receiver"), nil
			})
			input := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.tool + `"` + tc.arguments + `}}`)
			response, err := json.Marshal(s.HandleMessage(t.Context(), input))
			require.NoError(t, err)
			if tc.allow {
				require.Equal(t, 1, called)
				require.Contains(t, string(response), "inert receiver")
				return
			}
			require.Zero(t, called)
			require.Contains(t, string(response), `"error":`)
		})
	}
}

func TestNativeADBSelectionKeepsAttachedEndpointIndependent(t *testing.T) {
	t.Parallel()
	const serial = "example.invalid:5555"
	managed := nativeADBTarget{serial: serial}
	attached := nativeADBTarget{serial: serial, independent: true}
	require.Equal(t, []string{"-H", "localhost", "-P", "5037", "-s", serial}, managed.selectors())
	require.Equal(t, []string{"-s", serial}, attached.selectors())
}
