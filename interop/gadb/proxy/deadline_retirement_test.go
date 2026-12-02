package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type deadlineRetirementConn struct {
	net.Conn
	deadlineErr, closeErr            error
	deadlines, closes, reads, writes int
	replies                          io.Reader
}

func (c *deadlineRetirementConn) SetDeadline(time.Time) error { c.deadlines++; return c.deadlineErr }
func (c *deadlineRetirementConn) Close() error                { c.closes++; return c.closeErr }
func (c *deadlineRetirementConn) Read(p []byte) (int, error)  { c.reads++; return c.replies.Read(p) }
func (c *deadlineRetirementConn) Write(p []byte) (int, error) { c.writes++; return len(p), nil }

func TestMetadataAndDiscoveryDeadlineFailureRetireStream(t *testing.T) {
	for _, kind := range []string{"method", "list", "presence"} {
		t.Run(kind, func(t *testing.T) {
			failure, closeFailure := errors.New("deadline failed"), errors.New("close failed")
			conn := &deadlineRetirementConn{deadlineErr: failure, closeErr: closeFailure}
			rt := &RemoteTransport{conn: conn}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := rt.HasService(ctx, "valid")
			require.ErrorIs(t, err, context.Canceled)
			_, err = rt.HasService(t.Context(), "")
			require.Error(t, err)
			require.Zero(t, conn.deadlines)
			require.Zero(t, conn.closes)
			operation := "setting service discovery deadline"
			switch kind {
			case "method":
				operation = "setting method lookup deadline"
				_, err = rt.ResolveMethod(t.Context(), "test.IService", "valid")
			case "list":
				_, err = rt.ListServices(t.Context())
			case "presence":
				_, err = rt.HasService(t.Context(), "valid")
			}
			require.ErrorIs(t, err, failure)
			require.ErrorIs(t, err, closeFailure)
			require.ErrorContains(t, err, operation)
			_, err = rt.Transact(t.Context(), "test.IService", 1, 0, nil)
			require.ErrorIs(t, err, failure)
			require.ErrorIs(t, err, closeFailure)
			require.Equal(t, 1, conn.deadlines)
			require.Equal(t, 1, conn.closes)
			require.Zero(t, conn.reads)
			require.Zero(t, conn.writes)
		})
	}
}

func TestDiscoveryOrdinaryRefusalAllowsNextRequest(t *testing.T) {
	var replies bytes.Buffer
	require.NoError(t, WriteResponse(&replies, 1, []byte("fixture refused lookup")))
	require.NoError(t, WriteResponse(&replies, 0, []byte{1}))
	conn := &deadlineRetirementConn{replies: &replies}
	rt := &RemoteTransport{conn: conn}
	found, err := rt.HasService(t.Context(), "denied")
	require.False(t, found)
	require.ErrorContains(t, err, "fixture refused lookup")
	found, err = rt.HasService(t.Context(), "present")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 2, conn.writes)
	require.Zero(t, conn.closes)
}
