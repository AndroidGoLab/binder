package binder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/AndroidGoLab/binder/parcel"
)

// Dump asks b for its dump text, as `dumpsys <service> <args...>` does,
// by sending DUMP_TRANSACTION with the write end of a pipe followed by the
// argument count and UTF-16 arguments (BBinder::onTransact). It returns
// everything the service wrote before closing the pipe.
//
// The service's dump permission check applies (shell and root pass).
//
// Example: read the audio policy dump of media.audio_policy.
func Dump(
	ctx context.Context,
	b IBinder,
	args []string,
) (_ []byte, _err error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("dump: pipe: %w", err)
	}
	defer r.Close()

	// Read concurrently: the service writes during the transaction and
	// would block on a full pipe otherwise.
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(r)
		done <- result{data, err}
	}()

	data := parcel.New()
	defer func() { ReportParcelRecycleError(ctx, &_err, "dump", "request", data.Recycle()) }()
	data.WriteFileDescriptor(int32(w.Fd()))
	data.WriteInt32(int32(len(args)))
	for _, arg := range args {
		data.WriteString16(arg)
	}
	reply, txErr := b.Transact(ctx, DumpTransaction, 0, data)
	if reply != nil && reply != data {
		defer func() { ReportParcelRecycleError(ctx, &_err, "dump", "reply", reply.Recycle()) }()
	}
	// The service received its own copy; ours must go for EOF to arrive.
	closeErr := w.Close()
	if txErr != nil || closeErr != nil {
		r.Close()
		<-done
		return nil, fmt.Errorf("dump: %w", errors.Join(txErr, closeErr))
	}

	select {
	case res := <-done:
		if res.err != nil {
			return nil, fmt.Errorf("dump: read: %w", res.err)
		}
		return res.data, nil
	case <-ctx.Done():
		r.Close()
		<-done
		return nil, fmt.Errorf("dump: %w", ctx.Err())
	}
}
