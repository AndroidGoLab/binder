// Package shellcommand runs a Binder service's shell command, as the
// `cmd <service> <args...>` tool does, without spawning `cmd`.
package shellcommand

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/facebookincubator/go-belt/tool/logger"

	types "github.com/AndroidGoLab/binder/android/os/types"
	"github.com/AndroidGoLab/binder/binder"
	internalos "github.com/AndroidGoLab/binder/com/android/internal_/os"
	"github.com/AndroidGoLab/binder/parcel"
)

// ResultCode is the value the service passes to its ResultReceiver,
// the exit status `cmd` reports.
//
// Example: 0 for success, -1 for an unknown command in most services.
type ResultCode int32

// Stdio is the caller's side of the command's standard streams.
//
// Example: Stdio{Stdout: &out, Stderr: &errOut} runs with empty input.
type Stdio struct {
	// Stdin is lent to the service as its input; nil gives /dev/null.
	Stdin *os.File
	// Stdout receives the service's output; nil discards it.
	Stdout io.Writer
	// Stderr receives the service's error output; nil discards it.
	Stderr io.Writer
}

// Run sends SHELL_COMMAND_TRANSACTION to b and returns the result code
// once the service reported it and closed its output.
//
// The parcel follows Binder.onTransact (frameworks/base
// core/java/android/os/Binder.java): in, out and err file descriptors,
// the argument string array, a ShellCallback binder and a ResultReceiver
// binder. The ShellCallback is null: it only serves the service's
// requests to open caller-side files, which Run does not offer.
//
// Example: Run(ctx, thermal, []string{"override-status", "0"}, Stdio{Stdout: &out}).
func Run(
	ctx context.Context,
	b binder.IBinder,
	args []string,
	stdio Stdio,
) (_ ResultCode, _err error) {
	logger.Tracef(ctx, "Run(%q)", args)
	defer func() { logger.Tracef(ctx, "/Run(%q): %v", args, _err) }()

	stdin := stdio.Stdin
	if stdin == nil {
		devNull, err := os.Open(os.DevNull)
		if err != nil {
			return 0, fmt.Errorf("opening %s: %w", os.DevNull, err)
		}
		defer devNull.Close()
		stdin = devNull
	}
	stdout, err := binder.NewOutputPipe(ctx, writerOrDiscard(stdio.Stdout))
	if err != nil {
		return 0, fmt.Errorf("stdout: %w", err)
	}
	defer stdout.Close()
	stderr, err := binder.NewOutputPipe(ctx, writerOrDiscard(stdio.Stderr))
	if err != nil {
		return 0, fmt.Errorf("stderr: %w", err)
	}
	defer stderr.Close()

	receiver := resultReceiver{codes: make(chan ResultCode, 1)}
	receiverStub := internalos.NewResultReceiverStub(receiver)
	defer func() {
		if stub, ok := receiverStub.AsBinder().(*binder.StubBinder); ok {
			_err = errors.Join(_err, stub.Release(ctx))
		}
	}()

	if err := transactShellCommand(ctx, b, args, stdin, stdout, stderr, receiverStub.AsBinder()); err != nil {
		return 0, err
	}

	if err := errors.Join(stdout.Wait(ctx), stderr.Wait(ctx)); err != nil {
		return 0, fmt.Errorf("collecting output: %w", err)
	}
	select {
	case code := <-receiver.codes:
		return code, nil
	case <-ctx.Done():
		return 0, fmt.Errorf("awaiting result code: %w", ctx.Err())
	}
}

// transactShellCommand sends one SHELL_COMMAND_TRANSACTION and checks its reply.
//
// Example: called by Run once the pipes and the receiver exist.
func transactShellCommand(
	ctx context.Context,
	b binder.IBinder,
	args []string,
	stdin *os.File,
	stdout, stderr *binder.OutputPipe,
	resultReceiver binder.IBinder,
) (_err error) {
	data := parcel.New()
	defer func() { binder.ReportParcelRecycleError(ctx, &_err, "shell command", "request", data.Recycle()) }()
	data.WriteFileDescriptor(int32(stdin.Fd()))
	data.WriteFileDescriptor(stdout.FD())
	data.WriteFileDescriptor(stderr.FD())
	// A nil list would encode as -1 (null); services expect an array.
	data.WriteStringList(append([]string{}, args...))
	if err := binder.WriteBinderToParcel(ctx, data, nil, b.Transport()); err != nil {
		return fmt.Errorf("writing shell callback: %w", err)
	}
	if err := binder.WriteBinderToParcel(ctx, data, resultReceiver, b.Transport()); err != nil {
		return fmt.Errorf("writing result receiver: %w", err)
	}

	reply, err := b.Transact(ctx, binder.ShellTransaction, 0, data)
	if reply != nil && reply != data {
		defer func() { binder.ReportParcelRecycleError(ctx, &_err, "shell command", "reply", reply.Recycle()) }()
	}
	if err != nil {
		return fmt.Errorf("shell command transaction: %w", err)
	}
	// Java services reply with a status header (writeNoException); native
	// BBinder replies with an empty parcel.
	if reply != nil && reply != data && reply.Len() > 0 {
		if err := binder.ReadStatus(reply); err != nil {
			return fmt.Errorf("shell command transaction: %w", err)
		}
	}
	return nil
}

// resultReceiver receives the command's result code over IResultReceiver.
//
// Example: the service calls send(code, null) when its command finishes.
type resultReceiver struct {
	codes chan ResultCode
}

// Send records the first result code; later ones are dropped.
//
// Example: ShellCommand.exec reporting 0.
func (r resultReceiver) Send(
	_ context.Context,
	resultCode int32,
	_ types.Bundle,
) error {
	select {
	case r.codes <- ResultCode(resultCode):
	default:
	}
	return nil
}

// writerOrDiscard returns w, or io.Discard for nil.
//
// Example: a caller that only wants the result code passes nil writers.
func writerOrDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}
