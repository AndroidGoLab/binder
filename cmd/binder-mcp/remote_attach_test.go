//go:build linux

package main

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProxyAttachValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--proxy", "127.0.0.1:1234"}, "requires --mode remote"},
		{[]string{"--mode", "remote", "--serial=", "--proxy", "127.0.0.1:1234"}, "cannot combine"},
		{[]string{"--mode", "remote", "--proxy="}, "invalid --proxy"},
		{[]string{"--mode", "remote", "--proxy", "host:65536"}, "invalid --proxy"},
	} {
		cmd := newRootCmd()
		cmd.SetArgs(tc.args)
		require.ErrorContains(t, cmd.ExecuteContext(t.Context()), tc.want)
	}
}

func TestProxyAttachHandshakeFailureDoesNotStartManagedSession(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			err = conn.Close()
		}
		done <- err
	}()
	cmd := newRootCmd()
	cmd.SetArgs([]string{"--mode", "remote", "--proxy", listener.Addr().String()})
	require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "attaching to daemon")
	require.NoError(t, <-done)
}
