package gui

import (
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestCaptureFenceOwnerFollowsEnclosingDecode(t *testing.T) {
	for _, discard := range []bool{false, true} {
		var pipe [2]int
		require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC))
		defer closeTestDescriptor(t, pipe[1])
		wire := parcel.New()
		wire.WriteBool(false)
		wire.WriteBool(true)
		wire.WriteInt32(4)
		wire.WriteInt32(1)
		wire.WriteInt32(0)
		wire.WriteFileDescriptor(int32(pipe[0]))
		wire.WriteBool(false)
		wire.WriteBool(false)
		wire.WriteUint32(0)
		p := parcel.FromReceivedBytes(wire.Data(), wire.Objects())
		defer func() { require.NoError(t, p.Recycle()); require.NoError(t, wire.Recycle()) }()
		scope := p.BeginTypedFDDecode()
		var result ScreenCaptureResults
		require.NoError(t, result.UnmarshalParcel(p))
		owned := result
		defer func() { require.NoError(t, owned.Close()) }()
		require.Equal(t, int32(pipe[0]), result.FenceFD)
		_, err := unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
		require.NoError(t, err)
		if discard {
			// A staged result slot may be reset without revoking the journal's owner.
			result = ScreenCaptureResults{}
			err = errors.New("enclosing field rejected")
			scope.Finish(&err)
			_, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
			require.ErrorIs(t, err, unix.EBADF)
		} else {
			scope.Commit()
			_, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
			require.NoError(t, err)
			require.NoError(t, result.Close())
		}
		_, err = unix.FcntlInt(uintptr(pipe[1]), unix.F_GETFD, 0)
		require.NoError(t, err)
	}
}
