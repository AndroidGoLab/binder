package gui

import (
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestCaptureFenceOwnerFollowsEnclosingDecode checks all captured resources through an outer scope.
//
// Example: rolling back the result closes both adopted buffers and its fence once.
func TestCaptureFenceOwnerFollowsEnclosingDecode(t *testing.T) {
	for _, discard := range []bool{false, true} {
		var pipe [2]int
		require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC))
		defer closeTestDescriptor(t, pipe[1])
		var buffer, gainMap [2]int
		require.NoError(t, unix.Pipe2(buffer[:], unix.O_CLOEXEC))
		defer closeTestDescriptor(t, buffer[1])
		require.NoError(t, unix.Pipe2(gainMap[:], unix.O_CLOEXEC))
		defer closeTestDescriptor(t, gainMap[1])
		wire := parcel.New()
		wire.WriteBool(true)
		writeGraphicBuffer(wire, int32(buffer[0]))
		wire.WriteBool(true)
		wire.WriteInt32(4)
		wire.WriteInt32(1)
		wire.WriteInt32(0)
		wire.WriteFileDescriptor(int32(pipe[0]))
		wire.WriteBool(false)
		wire.WriteBool(false)
		wire.WriteUint32(0)
		wire.WriteBool(true)
		writeGraphicBuffer(wire, int32(gainMap[0]))
		wire.WriteFloat32(1)
		p := parcel.FromReceivedBytes(wire.Data(), wire.Objects())
		defer func() { require.NoError(t, p.Recycle()); require.NoError(t, wire.Recycle()) }()
		scope := p.BeginTypedFDDecode()
		var err error
		defer scope.Finish(&err)
		var result ScreenCaptureResults
		require.NoError(t, result.UnmarshalParcel(p))
		owned := result
		defer func() { require.NoError(t, owned.Close()) }()
		require.Equal(t, int32(pipe[0]), result.FenceFD)
		require.Equal(t, []int32{int32(buffer[0])}, result.Buffer.Handle.Fds)
		require.Equal(t, []int32{int32(gainMap[0])}, result.GainMap.Handle.Fds)
		for _, fd := range []int{pipe[0], buffer[0], gainMap[0]} {
			_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			require.NoError(t, err)
		}
		if discard {
			// A staged result slot may be reset without revoking the journal's owner.
			result = ScreenCaptureResults{}
			rejection := errors.New("enclosing field rejected")
			err = rejection
			scope.Finish(&err)
			require.Equal(t, rejection, err)
		} else {
			scope.Commit()
			for _, fd := range []int{pipe[0], buffer[0], gainMap[0]} {
				_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
				require.NoError(t, err)
			}
			require.NoError(t, result.Close())
		}
		for _, fd := range []int{pipe[0], buffer[0], gainMap[0]} {
			_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			require.ErrorIs(t, err, unix.EBADF)
		}
		_, err = unix.FcntlInt(uintptr(pipe[1]), unix.F_GETFD, 0)
		require.NoError(t, err)
	}
}
