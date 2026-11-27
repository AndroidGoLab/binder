package binder

import (
	"bytes"
	"context"
	"fmt"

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
	var out bytes.Buffer
	pipe, err := NewOutputPipe(ctx, &out)
	if err != nil {
		return nil, fmt.Errorf("dump: %w", err)
	}
	defer pipe.Close()

	data := parcel.New()
	defer func() { ReportParcelRecycleError(ctx, &_err, "dump", "request", data.Recycle()) }()
	data.WriteFileDescriptor(pipe.FD())
	// A nil list would encode as -1 (null); services expect an empty array.
	data.WriteStringList(append([]string{}, args...))
	reply, err := b.Transact(ctx, DumpTransaction, 0, data)
	if reply != nil && reply != data {
		defer func() { ReportParcelRecycleError(ctx, &_err, "dump", "reply", reply.Recycle()) }()
	}
	if err != nil {
		return nil, fmt.Errorf("dump: %w", err)
	}

	if err := pipe.Wait(ctx); err != nil {
		return nil, fmt.Errorf("dump: %w", err)
	}
	return out.Bytes(), nil
}
