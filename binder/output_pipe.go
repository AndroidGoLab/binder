package binder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/xaionaro-go/observability"
)

// OutputPipe is a pipe whose write end a service receives as a file
// descriptor and whose read end is copied into a writer concurrently, so
// a service writing during a transaction never blocks on a full pipe.
//
// Example: pass FD() in a DUMP_TRANSACTION parcel, then CloseWriteAndWait.
type OutputPipe struct {
	r, w *os.File
	// done is closed once the copier has stored copyErr and stopped.
	done    chan struct{}
	copyErr error
}

// NewOutputPipe creates a pipe whose read end is copied into dst until
// every holder of the write end closes it. After dst's first failure the
// rest is drained and discarded, never left in the pipe: a writer
// blocked on a full pipe would hold the service's binder thread.
//
// Example: p, err := NewOutputPipe(ctx, &buf); defer p.Close().
func NewOutputPipe(
	ctx context.Context,
	dst io.Writer,
) (*OutputPipe, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("pipe: %w", err)
	}
	p := &OutputPipe{r: r, w: w, done: make(chan struct{})}
	observability.Go(ctx,
		// Copy until EOF, which arrives once every write-end holder closed
		// it (or until Close closes r); keep the first error and drain
		// the remainder after a dst failure.
		//
		// Example: a service's dump text lands in dst.
		func(context.Context) {
			defer close(p.done)
			_, p.copyErr = io.Copy(dst, r)
			if p.copyErr == nil {
				return
			}
			if _, err := io.Copy(io.Discard, r); err != nil && !errors.Is(err, os.ErrClosed) {
				p.copyErr = errors.Join(p.copyErr, fmt.Errorf("draining: %w", err))
			}
		})
	return p, nil
}

// FD returns the write end to put into a parcel; the parcel borrows it.
//
// Example: data.WriteFileDescriptor(p.FD()).
func (p *OutputPipe) FD() int32 {
	return int32(p.w.Fd())
}

// CloseWriteAndWait closes the local write end, then returns once every
// remote holder closed its copy and dst received everything, or ctx ends.
//
// Example: call after the transaction returned, then read dst.
func (p *OutputPipe) CloseWriteAndWait(ctx context.Context) error {
	closeErr := p.w.Close()
	if closeErr != nil {
		closeErr = fmt.Errorf("closing write end: %w", closeErr)
	}
	select {
	case <-p.done:
		if p.copyErr != nil {
			return errors.Join(closeErr, fmt.Errorf("copying output: %w", p.copyErr))
		}
		return closeErr
	case <-ctx.Done():
		return errors.Join(closeErr, ctx.Err())
	}
}

// Close aborts the copy: it closes both ends and waits for the copier.
// It is safe after CloseWriteAndWait.
//
// Example: defer p.Close() right after NewOutputPipe.
func (p *OutputPipe) Close() error {
	var errs []error
	for _, f := range []*os.File{p.w, p.r} {
		if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
	}
	<-p.done
	return errors.Join(errs...)
}
