//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/server"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

func TestRemoteNativeClearRequiresExplicitMatchingTarget(t *testing.T) {
	for _, trial := range []struct {
		args        []string
		serial, err string
	}{
		{nil, "", ""},
		{[]string{"--enable-native-clear"}, "", "requires an explicit nonempty --serial"},
		{[]string{"--enable-native-clear", "--serial", "chosen"}, "chosen", ""},
		{[]string{"--serial", "chosen"}, "", ""},
		{[]string{"--proxy", "peer:7", "--enable-native-clear"}, "", "only for managed"},
		{[]string{"--proxy", "peer:7", "--native-read-serial", "other"}, "", ""},
		{[]string{"--proxy", "peer:7", "--native-clear-serial", "chosen"}, "chosen", ""},
		{[]string{"--native-clear-serial", "chosen"}, "", "requires --proxy"},
		{[]string{"--proxy", "peer:7", "--native-clear-serial="}, "", "requires a nonempty"},
		{[]string{"--proxy", "peer:7", "--native-read-serial", "other", "--native-clear-serial", "chosen"}, "", "must name the same ADB device"},
		{[]string{"--proxy", "peer:7", "--native-read-serial", "chosen", "--native-clear-serial", "chosen"}, "chosen", ""},
	} {
		flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
		flags.String("proxy", "", "")
		flags.String("serial", "", "")
		flags.String(nativeReadSerialFlag, "", "")
		flags.String(nativeClearSerialFlag, "", "")
		flags.Bool(enableNativeClearFlag, false, "")
		require.NoError(t, flags.Parse(trial.args))
		read, err := attachedNativeReadSerial(flags)
		require.NoError(t, err)
		got, err := remoteClearSerial(flags, read)
		if trial.err != "" {
			require.ErrorContains(t, err, trial.err)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, trial.serial, got)
		s := server.NewMCPServer("test", "1")
		var endpoint netip.AddrPort
		if !flags.Changed("proxy") {
			endpoint = netip.MustParseAddrPort("127.0.0.1:5037")
		}
		registerRemoteNativeClear(s, got, endpoint)
		if got == "" {
			require.Nil(t, s.GetTool("clear_logcat"))
			continue
		}
		tool := s.GetTool("clear_logcat").Tool
		require.Contains(t, tool.Description, `"chosen"`)
		if flags.Changed("proxy") {
			require.Contains(t, tool.Description, "not verified against the Binder peer")
		}
	}
}

func TestNativeClearStdioRejectsArgumentsBeforeControl(t *testing.T) {
	for _, request := range []string{`{"version":1,"buffer":0}`, `{"version":0}`, `{"version":1,"command":"clear 0"}`, `{"version":1} {}`} {
		var stdout bytes.Buffer
		require.Error(t, serveNativeClearStdio(t.Context(), strings.NewReader(request), &stdout, nil))
		require.Empty(t, stdout.String())
	}
	fixture := &logcatClearFixture{t: t, commands: make(chan string, 4), replies: [][]string{{"success\x00"}, {"busy\x00"}, {"success"}, {"success\x00"}}}
	var stdout bytes.Buffer
	require.NoError(t, serveNativeClearStdio(t.Context(), strings.NewReader(`{"version":1}`), &stdout, fixture))
	outcomes, err := decodeNativeClearResponse(&stdout)
	require.NoError(t, err)
	require.Equal(t, logcatClearAcknowledged, outcomes[0].status)
	require.Equal(t, logcatClearRejected, outcomes[1].status)
	require.Equal(t, logcatClearUnknown, outcomes[2].status)
	require.Equal(t, logcatClearAcknowledged, outcomes[3].status)
}

func TestRemoteNativeClearInvokesOnlySelectedPeerAndDoesNotReplay(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("ADB_SERVER_SOCKET", "tcp:ambient.invalid:1")
	t.Setenv("ANDROID_ADB_SERVER_ADDRESS", "ambient.invalid")
	t.Setenv("ANDROID_ADB_SERVER_PORT", "2")
	count := filepath.Join(dir, "calls")
	t.Setenv("PROOF_CLEAR_CALLS", count)
	script := `#!/bin/sh
printf x >> "$PROOF_CLEAR_CALLS"
[ "$1" = -L ] && [ "$2" = 'tcp:[::1]:5037' ] || exit 90
shift 2
[ "$#" -eq 10 ] && [ "$1" = -s ] && [ "$2" = chosen ] && [ "$3" = shell ] && [ "$4" = -T ] && [ "$5" = -e ] && [ "$6" = none ] && [ "$7" = exec ] && [ "$8" = /data/local/tmp/binder-mcp ] && [ "$9" = --mode ] && [ "${10}" = native-clear-stdio ] || exit 91
request=
IFS= read -r request
[ "$request" = '{"version":1}' ] || exit 92
case "$PROOF_CLEAR_MODE" in
 partial) printf '%s' '{"version":1,"outcomes":[{"buffer":"main","status":"acknowledged"},{"buffer":"system","status":"failed","detail":"busy"},{"buffer":"crash","status":"unknown","detail":"lost reply"},{"buffer":"kernel","status":"skipped","detail":"cancelled"}]}' ;;
 missing) exit 127 ;;
 *) printf '%s' '{"version":1,"outcomes":[' ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o700))
	flags := pflag.NewFlagSet("managed", pflag.ContinueOnError)
	flags.String("proxy", "", "")
	flags.String("serial", "", "")
	flags.String(nativeClearSerialFlag, "", "")
	flags.Bool(enableNativeClearFlag, false, "")
	s := newNativeMCPServer()
	call := func(args string) string {
		input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"clear_logcat","arguments":` + args + `}}`
		response, err := json.Marshal(s.HandleMessage(t.Context(), json.RawMessage(input)))
		require.NoError(t, err)
		return string(response)
	}
	serial, err := remoteClearSerial(flags, "")
	require.NoError(t, err)
	registerRemoteNativeClear(s, serial, netip.MustParseAddrPort("[::1]:5037"))
	require.Contains(t, call(`{}`), "not found")
	require.NoError(t, flags.Parse([]string{"--enable-native-clear", "--serial", "chosen"}))
	serial, err = remoteClearSerial(flags, "")
	require.NoError(t, err)
	registerRemoteNativeClear(s, serial, netip.MustParseAddrPort("[::1]:5037"))
	require.Contains(t, call(`{"buffer":0}`), "does not accept arguments")
	_, err = os.Stat(count)
	require.ErrorIs(t, err, os.ErrNotExist)
	t.Setenv("PROOF_CLEAR_MODE", "partial")
	reply := call(`{}`)
	require.Contains(t, reply, `"isError":true`)
	require.Contains(t, reply, "crash: unknown (lost reply)")
	require.Contains(t, reply, "kernel: skipped (cancelled)")
	t.Setenv("PROOF_CLEAR_MODE", "missing")
	reply = call(`{}`)
	require.Contains(t, reply, "outcome unknown")
	require.Contains(t, reply, "matching binder-mcp")
	require.Contains(t, reply, "exit status 127")
	t.Setenv("PROOF_CLEAR_MODE", "lost")
	reply = call(`{}`)
	require.Contains(t, reply, "outcome unknown")
	require.Contains(t, reply, "do not retry automatically")
	calls, err := os.ReadFile(count)
	require.NoError(t, err)
	require.Equal(t, "xxx", string(calls))
}
