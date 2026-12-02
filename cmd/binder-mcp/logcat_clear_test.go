//go:build linux

package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

type logcatClearFixture struct {
	t         *testing.T
	replies   [][]string
	commands  chan string
	onRequest func()
	opened    int
}

func (f *logcatClearFixture) DialContext(_ context.Context, network, address string) (net.Conn, error) {
	require.Equal(f.t, "unix", network)
	require.Equal(f.t, "/dev/socket/logd", address)
	require.Less(f.t, f.opened, len(f.replies))
	fragments := f.replies[f.opened]
	f.opened++
	client, peer := net.Pipe()
	go func() {
		defer peer.Close()
		command, err := bufio.NewReader(peer).ReadString(0)
		if err != nil {
			return
		}
		f.commands <- command
		if f.onRequest != nil {
			f.onRequest()
			_, _ = io.Copy(io.Discard, peer)
			return
		}
		for _, fragment := range fragments {
			if _, err := io.WriteString(peer, fragment); err != nil {
				return
			}
		}
	}()
	return client, nil
}

func TestDeviceClearUsesFixedDefaultBuffersAndNoReplay(t *testing.T) {
	require.Equal(t, "dumpAndClose lids=0,3,4,7 tail=100", logcatDumpRequest(100))
	fixture := &logcatClearFixture{t: t, commands: make(chan string, 4), replies: [][]string{{"suc", "cess\x00"}, {"busy\x00"}, {"success"}, {"success\x00"}}}
	outcomes := clearLocalLogcat(t.Context(), fixture)
	require.Equal(t, 4, fixture.opened)
	for i, want := range []string{"clear 0\x00", "clear 3\x00", "clear 4\x00", "clear 7\x00"} {
		require.Equal(t, want, <-fixture.commands)
		require.Equal(t, []logcatClearStatus{logcatClearAcknowledged, logcatClearRejected, logcatClearUnknown, logcatClearAcknowledged}[i], outcomes[i].status)
	}
	result := logcatClearToolResult(outcomes)
	require.True(t, result.IsError)
	text := result.Content[0].(mcp.TextContent).Text
	require.Contains(t, text, "main: acknowledged")
	require.Contains(t, text, "system: failed (logd is busy)")
	require.Contains(t, text, "crash: unknown")
	require.Contains(t, text, "kernel: acknowledged")
}

func TestDeviceClearRejectsNonExactResponses(t *testing.T) {
	fixture := &logcatClearFixture{t: t, commands: make(chan string, 4), replies: [][]string{{"successjunk\x00"}, {"Permission Denied\x00"}, {strings.Repeat("x", 128), "\x00"}, {"success\x00"}}}
	outcomes := clearLocalLogcat(t.Context(), fixture)
	require.Equal(t, 4, fixture.opened)
	require.Equal(t, logcatClearUnknown, outcomes[0].status)
	require.Equal(t, logcatClearRejected, outcomes[1].status)
	require.Equal(t, logcatClearUnknown, outcomes[2].status)
	require.Equal(t, logcatClearAcknowledged, outcomes[3].status)
}

func TestDeviceClearCancellationStopsFurtherSubmissions(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fixture := &logcatClearFixture{t: t, commands: make(chan string, 1), replies: [][]string{nil}, onRequest: cancel}
	outcomes := clearLocalLogcat(ctx, fixture)
	require.Equal(t, 1, fixture.opened)
	require.Equal(t, "clear 0\x00", <-fixture.commands)
	require.Equal(t, logcatClearUnknown, outcomes[0].status)
	for _, outcome := range outcomes[1:] {
		require.Equal(t, logcatClearSkipped, outcome.status)
	}
}
