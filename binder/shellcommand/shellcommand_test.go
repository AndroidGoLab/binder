package shellcommand

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/binder"
	internalos "github.com/AndroidGoLab/binder/com/android/internal_/os"
	"github.com/AndroidGoLab/binder/parcel"
)

// receiverTransport keeps the receivers registered by WriteBinderToParcel.
type receiverTransport struct {
	binder.VersionAwareTransport
	receivers map[uintptr]binder.TransactionReceiver
}

func (t *receiverTransport) RegisterReceiver(_ context.Context, r binder.TransactionReceiver) uintptr {
	cookie := uintptr(len(t.receivers) + 1)
	t.receivers[cookie] = r
	return cookie
}

func (t *receiverTransport) UnregisterReceiver(_ context.Context, cookie uintptr) error {
	delete(t.receivers, cookie)
	return nil
}

func (*receiverTransport) CanUnregisterReceiver() bool { return true }

// shellFakeBinder emulates Binder.onTransact(SHELL_COMMAND_TRANSACTION):
// it decodes the parcel, writes to the out/err descriptors and reports
// its result code through the ResultReceiver.
type shellFakeBinder struct {
	binder.IBinder
	transport  *receiverTransport
	stdout     string
	stderr     string
	resultCode int32
	javaReply  bool
	// noResult emulates a service that never calls the ResultReceiver,
	// as thermalservice does for callers it rejects.
	noResult bool

	gotCode     binder.TransactionCode
	gotArgs     []string
	gotStdin    string
	gotCallback parcel.BinderReference
}

func (b *shellFakeBinder) Transport() binder.VersionAwareTransport { return b.transport }

func (b *shellFakeBinder) Transact(
	ctx context.Context,
	code binder.TransactionCode,
	_ binder.TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	b.gotCode = code
	var fds [3]*os.File
	for i := range fds {
		fd, err := data.ReadFileDescriptor()
		if err != nil {
			return nil, err
		}
		// The kernel would hand the server its own copy of each descriptor.
		dup, err := syscall.Dup(int(fd))
		if err != nil {
			return nil, err
		}
		fds[i] = os.NewFile(uintptr(dup), "fd")
		defer fds[i].Close()
	}
	args, err := data.ReadStringList()
	if err != nil {
		return nil, err
	}
	b.gotArgs = args
	if b.gotCallback, err = data.ReadBinderReference(); err != nil {
		return nil, err
	}
	receiverRef, err := data.ReadBinderReference()
	if err != nil {
		return nil, err
	}
	if receiverRef.Kind != parcel.BinderReferenceLocal {
		return nil, fmt.Errorf("result receiver kind %d, want local", receiverRef.Kind)
	}

	stdin := make([]byte, 16)
	n, _ := fds[0].Read(stdin)
	b.gotStdin = string(stdin[:n])
	if _, err := fds[1].WriteString(b.stdout); err != nil {
		return nil, err
	}
	if _, err := fds[2].WriteString(b.stderr); err != nil {
		return nil, err
	}

	send := parcel.New()
	send.WriteInterfaceToken(internalos.DescriptorIResultReceiver)
	send.WriteInt32(b.resultCode)
	send.WriteInt32(0) // null Bundle
	for _, r := range b.transport.receivers {
		if b.noResult {
			break
		}
		if _, err := r.OnTransaction(ctx, internalos.TransactionIResultReceiverSend, send); err != nil {
			return nil, err
		}
	}

	reply := parcel.New()
	if b.javaReply {
		reply.WriteInt32(0) // writeNoException
	}
	return reply, nil
}

func newShellFake() *shellFakeBinder {
	return &shellFakeBinder{transport: &receiverTransport{receivers: map[uintptr]binder.TransactionReceiver{}}}
}

func TestRunEncodesParcelAndDecodesResultCode(t *testing.T) {
	t.Parallel()
	b := newShellFake()
	// Larger than a pipe buffer: Run must read while the service writes.
	b.stdout = strings.Repeat("Thermal status: 0\n", 8192)
	b.stderr = "warning\n"
	b.resultCode = -1
	b.javaReply = true

	stdinR, stdinW, err := os.Pipe()
	require.NoError(t, err)
	defer stdinR.Close()
	_, err = stdinW.WriteString("in")
	require.NoError(t, err)
	require.NoError(t, stdinW.Close())

	var out, errOut bytes.Buffer
	code, err := Run(context.Background(), b, []string{"override-status", "ü"}, Stdio{Stdin: stdinR, Stdout: &out, Stderr: &errOut})
	require.NoError(t, err)
	require.Equal(t, ResultCode(-1), code)
	require.Equal(t, binder.ShellTransaction, b.gotCode)
	require.Equal(t, []string{"override-status", "ü"}, b.gotArgs)
	require.Equal(t, parcel.BinderReferenceNull, b.gotCallback.Kind)
	require.Equal(t, "in", b.gotStdin)
	require.Equal(t, b.stdout, out.String())
	require.Equal(t, "warning\n", errOut.String())
	require.Empty(t, b.transport.receivers, "the result receiver must be unregistered")
}

func TestRunNativeEmptyReplyAndNilArgs(t *testing.T) {
	t.Parallel()
	b := newShellFake()
	b.resultCode = 0

	code, err := Run(context.Background(), b, nil, Stdio{})
	require.NoError(t, err)
	require.Equal(t, ResultCode(0), code)
	require.Equal(t, []string{}, b.gotArgs, "nil args must encode as an empty array, not null")
	require.Empty(t, b.gotStdin, "nil Stdin must read as /dev/null")
}

func TestRunWithoutResultEndsWithContext(t *testing.T) {
	t.Parallel()
	b := newShellFake()
	b.noResult = true

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, b, []string{"reset"}, Stdio{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, b.transport.receivers, "the result receiver must be unregistered")
}
