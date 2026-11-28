package binder

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// Dump asks b for its dump text, as `dumpsys <service> <args...>` does,
// by sending DUMP_TRANSACTION with the write end of a pipe followed by the
// arguments (BBinder::onTransact). It returns everything the service
// wrote before closing the pipe.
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
	defer
	// Abort the pipe's copier, keeping a close failure.
	//
	// Example: after the dump text was collected.
	func() {
		if err := pipe.Close(); err != nil {
			_err = errors.Join(_err, fmt.Errorf("dump: closing pipe: %w", err))
		}
	}()

	data := parcel.New()
	defer
	// Recycle the request, keeping a recycle failure.
	//
	// Example: after the transaction.
	func() { ReportParcelRecycleError(ctx, &_err, "dump", "request", data.Recycle()) }()
	data.WriteFileDescriptor(pipe.FD())
	WriteTransactionArgs(data, args)
	reply, err := b.Transact(ctx, DumpTransaction, 0, data)
	if reply != nil && reply != data {
		defer
		// Recycle the reply, keeping a recycle failure.
		//
		// Example: after the transaction.
		func() { ReportParcelRecycleError(ctx, &_err, "dump", "reply", reply.Recycle()) }()
	}
	if err != nil {
		return nil, fmt.Errorf("dump: %w", err)
	}

	if err := pipe.CloseWriteAndWait(ctx); err != nil {
		return nil, fmt.Errorf("dump: %w", err)
	}
	return out.Bytes(), nil
}

// WriteTransactionArgs writes args as the non-null String16 array that
// Binder.java's DUMP and SHELL_COMMAND handlers read with readStringArray
// (BBinder's dump reads the same count-prefixed form); nil writes an
// empty array, never null.
//
// Example: WriteTransactionArgs(data, []string{"override-status", "0"}).
func WriteTransactionArgs(
	data *parcel.Parcel,
	args []string,
) {
	data.WriteInt32(int32(len(args)))
	for _, arg := range args {
		data.WriteString16(arg)
	}
}
