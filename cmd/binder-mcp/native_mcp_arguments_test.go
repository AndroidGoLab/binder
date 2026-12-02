//go:build linux

package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

type inertLogcatReader struct {
	read func(nativeLogcatRequest) (string, error)
}

func (r inertLogcatReader) readLogcat(_ context.Context, query nativeLogcatRequest) (string, error) {
	return r.read(query)
}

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
			if tc.tool == getLogcatTool {
				registerGetLogcat(s, "", inertLogcatReader{read: func(got nativeLogcatRequest) (string, error) {
					called++
					require.NotNil(t, tc.want)
					require.Equal(t, *tc.want, got)
					return "inert receiver", nil
				}})
			} else {
				s.AddTool(mcp.NewTool(tc.tool), func(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					called++
					return mcp.NewToolResultText("inert receiver"), nil
				})
			}
			input := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.tool + `"` + tc.arguments + `}}`)
			response, err := json.Marshal(s.HandleMessage(t.Context(), input))
			require.NoError(t, err)
			if tc.allow {
				require.Equal(t, 1, called)
				require.Contains(t, string(response), "inert receiver")
				return
			}
			require.Zero(t, called)
			require.Regexp(t, `"error":|"isError":true`, string(response))
		})
	}
}

func TestNativeADBSelectionKeepsAttachedEndpointIndependent(t *testing.T) {
	t.Parallel()
	const serial = "example.invalid:5555"
	attached := nativeADBTarget{serial: serial}
	for _, trial := range []struct{ endpoint, socket string }{
		{"127.0.0.1:5037", "tcp:127.0.0.1:5037"},
		{"[::1]:5037", "tcp:[::1]:5037"},
	} {
		managed := nativeADBTarget{serial: serial, endpoint: netip.MustParseAddrPort(trial.endpoint)}
		require.Equal(t, []string{"-L", trial.socket, "-s", serial}, managed.selectors())
	}
	require.Equal(t, []string{"-s", serial}, attached.selectors())
}
