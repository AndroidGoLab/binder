package binder

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// failingWriter rejects every write, like a host that went away.
type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestOutputPipeDrainsAfterDestinationFails(t *testing.T) {
	t.Parallel()
	dstErr := errors.New("destination gone")
	p, err := NewOutputPipe(context.Background(), failingWriter{dstErr})
	require.NoError(t, err)
	defer p.Close()

	// A service writing more than a pipe buffer must not block once the
	// destination failed: it would hold the service's binder thread.
	written := make(chan error, 1)
	go func() {
		_, err := p.w.Write(bytes.Repeat([]byte("x"), 2<<20))
		written <- err
	}()
	select {
	case err := <-written:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the writer blocked on a full pipe after the destination failed")
	}

	require.ErrorIs(t, p.CloseWriteAndWait(context.Background()), dstErr)
}
