package pm

import (
	"context"
	"encoding/binary"
	"os"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/tools/pkg/testutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// descriptorFixtureBinder supplies received reply bytes to a generated proxy.
//
// Example: exercise descriptor transfer without a Binder device.
type descriptorFixtureBinder struct {
	*testutil.MockBinder
	reply   []byte
	objects []uint64
}

// Transact returns an owned incoming reply.
//
// Example: model a kernel-delivered ParcelFileDescriptor.
func (b *descriptorFixtureBinder) Transact(
	_ context.Context,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	return parcel.FromReceivedBytes(b.reply, b.objects), nil
}

// TestGeneratedProxyReceivedDescriptor tests ownership across reply recycling.
//
// Example: consume a metadata descriptor after GetAppMetadataFd returns.
func TestGeneratedProxyReceivedDescriptor(t *testing.T) {
	t.Parallel()

	// Android 10 NDK ParcelFileDescriptor: status, non-null marker, hasComm,
	// then a 64-bit flat_binder_object at offset 12. Only its runtime fd at
	// offset 20 is patched. This is source-derived, not a device capture:
	// https://android.googlesource.com/platform/frameworks/native/+/android-10.0.0_r1/libs/binder/ndk/parcel.cpp
	// https://android.googlesource.com/platform/frameworks/native/+/android-10.0.0_r1/libs/binder/Parcel.cpp
	for _, malformed := range []bool{false, true} {
		reader, writer, err := os.Pipe()
		require.NoError(t, err)
		fd, err := unix.Dup(int(reader.Fd()))
		require.NoError(t, err)
		require.NoError(t, reader.Close())
		t.Cleanup(func() { _ = writer.Close() })

		fixture := []byte{
			0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0,
			0x85, 0x2a, 0x64, 0x66, 0x7f, 0x01, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		}
		binary.LittleEndian.PutUint32(fixture[20:24], uint32(fd))
		if malformed {
			fixture[8] = 1 // Claims a communication descriptor which is absent.
		}
		remote := &descriptorFixtureBinder{MockBinder: testutil.NewMockBinder(), reply: fixture, objects: []uint64{12}}
		got, err := NewPackageManagerProxy(remote).GetAppMetadataFd(context.Background(), "example")
		if malformed {
			require.Error(t, err)
			_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			require.ErrorIs(t, err, unix.EBADF)
			continue
		}
		require.NoError(t, err)
		require.EqualValues(t, fd, got)
		_, err = writer.Write([]byte("x"))
		require.NoError(t, err)
		file := os.NewFile(uintptr(got), "metadata")
		var data [1]byte
		_, err = file.Read(data[:])
		require.NoError(t, err)
		require.Equal(t, byte('x'), data[0])
		require.NoError(t, file.Close())
	}
}
