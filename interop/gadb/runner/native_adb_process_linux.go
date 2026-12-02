//go:build linux

package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// ManagedNativeMode is the fixed host helper entrypoint, not a device shell service.
	//
	// Example: binder-mcp re-executes itself with this mode and a preselected socket.
	ManagedNativeMode = "managed-native-stdio"
	// ManagedNativeFD is the inherited, already selected TCP exchange in the helper.
	//
	// Example: there is no endpoint flag or device discovery in the helper.
	ManagedNativeFD = 3
)

// NativeADBOperation is the closed set of managed native helper operations.
//
// Example: a finite logcat read and a literal directory read share the typed read operation.
type NativeADBOperation byte

const (
	// NativeADBRead is the entry for finite logcat and literal directory reads.
	//
	// Example: caller-controlled path text is carried as JSON input only.
	NativeADBRead NativeADBOperation = iota + 1
	// NativeADBClear is the entry for an already admitted clear request.
	//
	// Example: read registration never submits this operation.
	NativeADBClear
)

// Run starts the current binary's fixed host helper with one preselected socket and reaps it.
//
// Example: a failure before Start cannot submit a clear; a failure after Start is ambiguous.
func (b *NativeADBBinding) Run(
	ctx context.Context,
	op NativeADBOperation,
	in io.Reader,
	out io.Writer,
	diagnostic io.Writer,
) (bool, error) {
	if b.err != nil {
		return false, fmt.Errorf("managed ADB binding unavailable: %w", b.err)
	}
	if b.anchor == nil {
		return false, fmt.Errorf("missing managed ADB binding")
	}
	if op != NativeADBRead && op != NativeADBClear {
		return false, fmt.Errorf("invalid managed native operation %d", op)
	}
	file, err := b.prepare(ctx)
	if err != nil {
		return false, err
	}

	// Unlike adb, this fixed mode cannot manage the shared server or its forwards.
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "--mode", ManagedNativeMode)
	cmd.ExtraFiles = []*os.File{file}
	cmd.Stdin = io.MultiReader(bytes.NewReader([]byte{byte(op)}), in)
	cmd.Stdout = out
	cmd.Stderr = diagnostic
	cmd.WaitDelay = time.Second
	startErr := cmd.Start()
	closeErr := file.Close() // The child is now the only owner of the exchange.
	if startErr != nil {
		return false, errors.Join(startErr, closeErr)
	}
	return true, errors.Join(cmd.Wait(), closeErr, ctx.Err())
}

// prepare selects one transport on the same connection later used by the helper.
//
// Example: the helper cannot reconnect when its inherited socket stops working.
func (b *NativeADBBinding) prepare(ctx context.Context) (*os.File, error) {
	conn, err := dialNativeADB(ctx, b.endpoint)
	if err != nil {
		return nil, fmt.Errorf("borrowing selected ADB endpoint %s: %w", b.endpoint, err)
	}
	if err := verifyNativeADBTransport(ctx, conn, b.serial, b.id); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	// Check after the new connection has received its identity. A closed original
	// socket invalidates the binding even if a replacement reused the numeric ID.
	if err := b.checkAnchor(); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	file, dupErr := conn.File()
	if err := errors.Join(dupErr, conn.Close()); err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, err
	}
	return file, nil
}

// checkAnchor verifies that the original server socket has not observably retired.
//
// Example: an ordinary restart cannot be passed off as the original by reusing its transport ID.
func (b *NativeADBBinding) checkAnchor() error {
	raw, err := b.anchor.SyscallConn()
	if err != nil {
		return fmt.Errorf("checking original ADB connection: %w", err)
	}
	var pollErr error
	controlErr := raw.Control(
		// Check for unexpected data, peer shutdown, or a socket error without consuming any bytes.
		//
		// Example: a TCP FIN is readable even when the new connection returned the original ID.
		func(fd uintptr) {
			poll := [1]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN | unix.POLLRDHUP}}
			for {
				n, err := unix.Poll(poll[:], 0)
				switch {
				case errors.Is(err, unix.EINTR):
					continue
				case err != nil:
					pollErr = err
				case n != 0:
					pollErr = fmt.Errorf("original ADB connection is no longer valid")
				}
				return
			}
		})
	return errors.Join(controlErr, pollErr)
}
