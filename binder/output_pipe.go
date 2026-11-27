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
// Example: pass FD() in a DUMP_TRANSACTION parcel, then Wait for the text.
type OutputPipe struct {
	r, w *os.File
	done chan error
}

// NewOutputPipe creates a pipe whose read end is copied into dst until
// every holder of the write end closes it.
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
	p := &OutputPipe{r: r, w: w, done: make(chan error, 1)}
	observability.Go(ctx,
		// Copy until EOF, which arrives once every write-end holder closed it.
		//
		// Example: a service's dump text lands in dst.
		func(context.Context) {
			_, err := io.Copy(dst, r)
			p.done <- err
		})
	return p, nil
}

// FD returns the write end to put into a parcel; the parcel borrows it.
//
// Example: data.WriteFileDescriptor(p.FD()).
func (p *OutputPipe) FD() int32 {
	return int32(p.w.Fd())
}

// Wait closes the local write end and returns once every remote holder
// closed its copy and dst received everything, or ctx ends.
//
// Example: call after the transaction returned, then read dst.
func (p *OutputPipe) Wait(ctx context.Context) error {
	closeErr := p.w.Close()
	select {
	case err := <-p.done:
		p.done <- err
		if err != nil {
			return errors.Join(closeErr, fmt.Errorf("read: %w", err))
		}
		return closeErr
	case <-ctx.Done():
		return errors.Join(closeErr, ctx.Err())
	}
}

// Close aborts the copy: it closes both ends and waits for the copier.
// It is safe after Wait.
//
// Example: defer p.Close() right after NewOutputPipe.
func (p *OutputPipe) Close() error {
	var errs []error
	for _, f := range []*os.File{p.w, p.r} {
		if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, err)
		}
	}
	err := <-p.done
	p.done <- err
	return errors.Join(errs...)
}
