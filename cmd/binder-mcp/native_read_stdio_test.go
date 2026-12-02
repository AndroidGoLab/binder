//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestNativeReadStdioOnlyAcceptsTypedRequests(t *testing.T) {
	for _, input := range []string{`{"version":1,"command":"uptime"}`, `{"version":1,"clear_logcat":{}}`, `{"version":1,"list_directory":{"path":"/","command":"pwd"}}`, `{"version":1,"list_directory":{"path":"/"},"get_logcat":{"lines":100}}`, `{"version":2,"list_directory":{"path":"/"}}`, `{} {}`, strings.Repeat(" ", nativeReadRequestLimit+1)} {
		var stdout bytes.Buffer
		require.Error(t, serveNativeReadStdio(t.Context(), strings.NewReader(input), &stdout))
		require.Empty(t, stdout.String())
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a; literal $(path)")
	require.NoError(t, os.WriteFile(path, []byte("entry"), 0o600))
	req, err := json.Marshal(nativeReadRequest{Version: nativeReadProtocol, Directory: &nativeDirectoryRequest{Path: dir}})
	require.NoError(t, err)
	var stdout bytes.Buffer
	require.NoError(t, serveNativeReadStdio(t.Context(), bytes.NewReader(req), &stdout))
	reply, err := decodeNativeReadJSON[nativeReadResponse](&stdout, nativeReadResponseLimit)
	require.NoError(t, err)
	require.Empty(t, reply.Error)
	require.NotNil(t, reply.Text)
	require.Contains(t, *reply.Text, "a; literal $(path)")
}

func TestRemoteNativeReadUsesFixedSelectedProcessAndTypedStdin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	_, err := runRemoteNativeRead(t.Context(), nativeADBTarget{attachedSerial: "chosen-device"}, nativeReadRequest{Logcat: &nativeLogcatRequest{Lines: 3}})
	require.Error(t, err)
	script := `#!/bin/sh
[ "$#" -eq 10 ] && [ "$1" = -s ] && [ "$2" = chosen-device ] && [ "$3" = shell ] && [ "$4" = -T ] && [ "$5" = -e ] && [ "$6" = none ] && [ "$7" = exec ] && [ "$8" = /data/local/tmp/binder-mcp ] && [ "$9" = --mode ] && [ "${10}" = native-read-stdio ] || exit 91
request=
IFS= read -r request
[ "$request" = '{"version":1,"list_directory":{"path":"/a literal;$(false)"}}' ] || exit 92
printf 'isolated diagnostic\n' >&2
printf '%s' '{"version":1,"text":"device reply"}'
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o700))
	got, err := runRemoteNativeRead(t.Context(), nativeADBTarget{attachedSerial: "chosen-device"}, nativeReadRequest{Directory: &nativeDirectoryRequest{Path: "/a literal;$(false)"}})
	require.NoError(t, err)
	require.Equal(t, "device reply", got)
	got, err = runRemoteNativeRead(t.Context(), nativeADBTarget{attachedSerial: "wrong-device"}, nativeReadRequest{Directory: &nativeDirectoryRequest{Path: "/a literal;$(false)"}})
	require.ErrorContains(t, err, "exit status 91")
	require.Empty(t, got)
}

func TestAttachedNativeReadSelectionAndMCP(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	script := `#!/bin/sh
[ "$2" = independent ] || exit 91
request=
IFS= read -r request
case "$request" in
 *'"lines":1'*) printf '%s' '{"version":1,"text":""}' ;;
 *'"lines":2'*) printf '%s' '{"version":1,"text":"","error":"read failed"}' ;;
 *'"lines":3'*) printf '%s' '{"version":0,"text":""}' ;;
 *'"lines":5'*) printf '%s' '{"version":1}' ;;
 *'"lines":6'*) printf '%s' '{"version":1,"text":null}' ;;
 *) exit 127 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o700))
	for _, trial := range []struct {
		args []string
		want string
		err  string
	}{
		{args: []string{"--proxy", "borrowed.example:7488"}},
		{args: []string{"--proxy", "borrowed.example:7488", "--native-read-serial", "independent"}, want: "independent"},
		{args: []string{"--proxy", "borrowed.example:7488", "--native-read-serial="}, err: "nonempty ADB serial"},
		{args: []string{"--native-read-serial", "independent"}, err: "requires --proxy"},
	} {
		flags := pflag.NewFlagSet("", pflag.ContinueOnError)
		flags.String("proxy", "", "")
		flags.String(nativeReadSerialFlag, "", "")
		require.NoError(t, flags.Parse(trial.args))
		serial, err := attachedNativeReadSerial(flags)
		if trial.err != "" {
			require.ErrorContains(t, err, trial.err)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, trial.want, serial)
		s := server.NewMCPServer("test", "1")
		registerRemoteNativeReads(s, nativeADBTarget{attachedSerial: serial})
		if serial == "" {
			require.Empty(t, s.ListTools())
			continue
		}
		require.Len(t, s.ListTools(), 2)
		for _, name := range []string{"get_logcat", "list_directory"} {
			require.Contains(t, s.GetTool(name).Tool.Description, `"independent"`)
			require.Contains(t, s.GetTool(name).Tool.Description, "not verified against the Binder peer")
		}
		for _, call := range []struct{ body, outcome string }{
			{`{"lines":1}`, `"isError":true`},
			{`{"lines":2}`, `read failed`},
			{`{"lines":3}`, `incompatible native read peer`},
			{`{"lines":4}`, `requires a matching binder-mcp`},
			{`{"lines":5}`, `missing text`},
			{`{"lines":6}`, `missing text`},
		} {
			input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_logcat","arguments":` + call.body + `}}`
			reply, err := json.Marshal(s.HandleMessage(t.Context(), json.RawMessage(input)))
			require.NoError(t, err)
			if call.body == `{"lines":1}` {
				require.NotContains(t, string(reply), call.outcome)
				require.Contains(t, string(reply), `"text":""`)
				continue
			}
			assert.Contains(t, string(reply), `"isError":true`, call.body)
			assert.Contains(t, string(reply), call.outcome, call.body)
		}
	}
}

func TestAttachedNativeReadReapsOwnedLocalProcess(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	// The child announces its PID, then waits on a private FIFO without forking.
	ready := filepath.Join(dir, "started")
	hold := filepath.Join(dir, "hold")
	require.NoError(t, unix.Mkfifo(ready, 0o600))
	require.NoError(t, unix.Mkfifo(hold, 0o600))
	reader, err := os.OpenFile(ready, os.O_RDWR|unix.O_NONBLOCK, 0)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })
	require.NoError(t, reader.SetReadDeadline(time.Now().Add(4*time.Second)))
	t.Setenv("PROOF_CHILD_FIFO", ready)
	t.Setenv("PROOF_CHILD_HOLD", hold)
	t.Setenv("ADB_SERVER_SOCKET", "tcp:ambient.invalid:1")
	t.Setenv("ANDROID_ADB_SERVER_ADDRESS", "ambient.invalid")
	t.Setenv("ANDROID_ADB_SERVER_PORT", "2")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "adb"), []byte(`#!/bin/sh
[ "$*" = '-s chosen-device shell -T -e none exec /data/local/tmp/binder-mcp --mode native-read-stdio' ] || exit 91
printf '%s\n' "$$" > "$PROOF_CHILD_FIFO"
IFS= read -r held < "$PROOF_CHILD_HOLD"
exit 92
`), 0o700))
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan error, 1)
	go func() {
		_, err := runRemoteNativeRead(ctx, nativeADBTarget{attachedSerial: "chosen-device"}, nativeReadRequest{Logcat: &nativeLogcatRequest{Lines: 1}})
		finished <- err
	}()
	defer func() {
		cancel()
		if finished != nil {
			<-finished
		}
	}()
	identity, err := bufio.NewReader(reader).ReadString('\n')
	if errors.Is(err, os.ErrDeadlineExceeded) {
		select {
		case childErr := <-finished:
			finished = nil
			t.Fatalf("child did not reach managed ready handshake: %v", childErr)
		default:
		}
	}
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(identity))
	require.NoError(t, err)
	fd, err := unix.PidfdOpen(pid, 0)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, unix.Close(fd)) })
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(poll, 0)
	require.NoError(t, err)
	require.Zero(t, n)
	cancel()
	err = <-finished
	finished = nil
	require.ErrorIs(t, err, context.Canceled)
	var childExit *exec.ExitError
	require.ErrorAs(t, err, &childExit)
	n, err = unix.Poll(poll, 0)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.ErrorIs(t, unix.PidfdSendSignal(fd, 0, nil, 0), unix.ESRCH)
	t.Logf("attached child %d was live, retired and reaped (retained pidfd)", pid)
}

func TestLogcatPartialRemainsMCPErrorThroughNativePeer(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "adb"), []byte(`#!/bin/sh
[ "$1" = -s ] && [ "$2" = chosen-device ] || exit 91
printf '%s' "$PROOF_READ_REPLY"
`), 0o700))
	server := server.NewMCPServer("test", "1")
	registerRemoteNativeReads(server, nativeADBTarget{attachedSerial: "chosen-device"})

	for _, trial := range []struct {
		name        string
		wantedError error
		limit       int
	}{
		{"small", nil, 1000},
		{"escape-heavy expansion", errLogcatOutputLimit, 100},
	} {
		t.Run(trial.name, func(t *testing.T) {
			frames := logcatTestReader{
				logcatFixture(0, 1, 4, "A", "prefix\x01"),
				logcatFixture(0, 2, 4, "A", strings.Repeat("\x01\n", 8)),
			}
			text, err := renderLogcatSnapshot(&frames, 2, logcatFilter{global: 2}, "", time.UTC, trial.limit)
			require.ErrorIs(t, err, trial.wantedError)
			var encoded bytes.Buffer
			require.NoError(t, writeNativeReadResponse(&encoded, text, err))
			t.Setenv("PROOF_READ_REPLY", encoded.String())
			input := json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_logcat","arguments":{"lines":2}}}`)
			reply, marshalErr := json.Marshal(server.HandleMessage(t.Context(), input))
			require.NoError(t, marshalErr)
			require.Contains(t, string(reply), `prefix\u0001`)
			device := nativeReadToolResult("logcat", text, err)
			if trial.wantedError != nil {
				require.True(t, device.IsError)
				require.Contains(t, string(reply), `"isError":true`)
				require.Contains(t, string(reply), "Partial output before failure:")
				require.Contains(t, string(reply), errLogcatOutputLimit.Error())
			} else {
				require.False(t, device.IsError)
				require.NotContains(t, string(reply), `"isError":true`)
			}
		})
	}
}
