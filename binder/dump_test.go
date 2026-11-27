package binder

import (
	"context"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// dumpFakeBinder emulates BBinder::onTransact(DUMP_TRANSACTION): it reads
// the fd, argc and UTF-16 args, then writes its output to the fd.
type dumpFakeBinder struct {
	IBinder
	output   string
	gotCode  TransactionCode
	gotFlags TransactionFlags
	gotArgs  []string
}

func (b *dumpFakeBinder) Transact(
	_ context.Context,
	code TransactionCode,
	flags TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	b.gotCode, b.gotFlags = code, flags
	fd, err := data.ReadFileDescriptor()
	if err != nil {
		return nil, err
	}
	argc, err := data.ReadInt32()
	if err != nil {
		return nil, err
	}
	for range argc {
		arg, err := data.ReadString16()
		if err != nil {
			return nil, err
		}
		b.gotArgs = append(b.gotArgs, arg)
	}
	// The kernel would hand the server its own copy of the descriptor.
	dup, err := syscall.Dup(int(fd))
	if err != nil {
		return nil, err
	}
	w := os.NewFile(uintptr(dup), "dump")
	defer w.Close()
	if _, err := w.WriteString(b.output); err != nil {
		return nil, err
	}
	return parcel.New(), nil
}

func TestDumpWritesFDAndArgsAndReadsOutput(t *testing.T) {
	// Larger than a pipe buffer: Dump must read while the server writes.
	output := strings.Repeat("Port ID: 1; {AUDIO_DEVICE_OUT_SPEAKER, @:}\n", 4096)
	b := &dumpFakeBinder{output: output}

	got, err := Dump(context.Background(), b, []string{"--a", "ü"})
	require.NoError(t, err)
	require.Equal(t, output, string(got))
	require.Equal(t, DumpTransaction, b.gotCode)
	require.Equal(t, TransactionFlags(0), b.gotFlags)
	require.Equal(t, []string{"--a", "ü"}, b.gotArgs)
}

func TestDumpNoArgs(t *testing.T) {
	b := &dumpFakeBinder{output: "x"}
	got, err := Dump(context.Background(), b, nil)
	require.NoError(t, err)
	require.Equal(t, "x", string(got))
	require.Empty(t, b.gotArgs)
}
