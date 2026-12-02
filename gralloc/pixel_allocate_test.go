package gralloc

import (
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestPixelDescriptor checks the supported gralloc4 descriptor geometry.
//
// Example: invalid dimensions never produce an allocation request.
func TestPixelDescriptor(t *testing.T) {
	desc, err := pixelDescriptor(360, 800)
	require.NoError(t, err)
	require.Len(t, desc, 37)
	require.Equal(t, uint32(40), binary.LittleEndian.Uint32(desc))
	require.Equal(t, uint32(360), binary.LittleEndian.Uint32(desc[4:]))
	require.Equal(t, uint32(800), binary.LittleEndian.Uint32(desc[8:]))
	_, err = pixelDescriptor(0, 800)
	require.Error(t, err)
}

// TestReadPixelAllocationOwnsBorrowedFD verifies independent descriptor ownership.
//
// Example: a decoded buffer remains valid after its caller closes the source FD.
func TestReadPixelAllocationOwnsBorrowedFD(t *testing.T) {
	var fds [2]int
	require.NoError(t, unix.Pipe(fds[:]))
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])
	var comm [2]int
	require.NoError(t, unix.Pipe(comm[:]))
	defer unix.Close(comm[0])
	defer unix.Close(comm[1])
	p := parcel.New()
	outer := parcel.WriteParcelableHeader(p)
	p.WriteInt32(2)
	p.WriteInt32(1)
	p.WriteInt32(1)
	inner := parcel.WriteParcelableHeader(p)
	p.WriteInt32(1)
	p.WriteInt32(1)
	p.WriteInt32(1)
	p.WriteFileDescriptor(int32(fds[0]))
	p.WriteFileDescriptor(int32(comm[0]))
	p.WriteInt32(0)
	parcel.WriteParcelableFooter(p, inner)
	parcel.WriteParcelableFooter(p, outer)
	p.SetPosition(0)
	_, handles, err := readPixelAllocation(p, 1)
	require.NoError(t, err)
	require.Len(t, handles, 1)
	require.NotEqual(t, int32(fds[0]), handles[0].Fds[0])
	require.NoError(t, unix.Close(int(handles[0].Fds[0])))
	for _, original := range []int{fds[0], comm[0]} {
		_, err := unix.FcntlInt(uintptr(original), unix.F_GETFD, 0)
		require.NoError(t, err)
	}
}

// TestPixelReplyCommAndLayout checks the actual reply-body handoff with independent receipts.
//
// Example: dimension rejection after acquisition closes received FDs but not sender originals.
func TestPixelReplyCommAndLayout(t *testing.T) {
	for _, changedWidth := range []bool{false, true} {
		var data, comm [2]int
		require.NoError(t, unix.Pipe2(data[:], unix.O_CLOEXEC))
		defer unix.Close(data[0])
		defer unix.Close(data[1])
		require.NoError(t, unix.Pipe2(comm[:], unix.O_CLOEXEC))
		defer unix.Close(comm[0])
		defer unix.Close(comm[1])
		receivedData, err := unix.Dup(data[0])
		require.NoError(t, err)
		receivedSecond, err := unix.Dup(data[0])
		require.NoError(t, err)
		receivedComm, err := unix.Dup(comm[0])
		require.NoError(t, err)
		meta := pixelHandle()
		wire := parcel.New()
		defer wire.Recycle()
		wire.WriteInt32(1)
		outer := parcel.WriteParcelableHeader(wire)
		wire.WriteInt32(meta.Stride)
		wire.WriteInt32(1)
		wire.WriteInt32(1)
		inner := parcel.WriteParcelableHeader(wire)
		wire.WriteInt32(gchipsDescriptorCount)
		wire.WriteInt32(1)
		wire.WriteInt32(1)
		wire.WriteFileDescriptor(int32(receivedData))
		wire.WriteFileDescriptor(int32(receivedComm))
		wire.WriteParcelFileDescriptor(int32(receivedSecond))
		wire.WriteInt32(int32(len(meta.Handle.Ints)))
		for _, word := range meta.Handle.Ints {
			wire.WriteInt32(word)
		}
		parcel.WriteParcelableFooter(wire, inner)
		parcel.WriteParcelableFooter(wire, outer)
		reply := parcel.FromReceivedBytes(wire.Data(), wire.Objects())
		defer reply.Recycle()
		width := int32(meta.Width)
		if changedWidth {
			width++
		}
		buffers, err := decodePixelAllocationReply(reply, width, int32(meta.Height), 1)
		defer CloseBuffers(buffers)
		_, commErr := unix.FcntlInt(uintptr(receivedComm), unix.F_GETFD, 0)
		require.ErrorIs(t, commErr, unix.EBADF)
		_, fdErr := unix.FcntlInt(uintptr(receivedData), unix.F_GETFD, 0)
		if changedWidth {
			require.ErrorContains(t, err, "inconsistent gralloc dimensions")
			require.Nil(t, buffers)
			require.ErrorIs(t, fdErr, unix.EBADF)
		} else {
			require.NoError(t, err)
			require.NoError(t, fdErr)
			require.Len(t, buffers, 1)
			require.Equal(t, []int32{int32(receivedData), int32(receivedSecond)}, buffers[0].Handle.Fds)
			require.NoError(t, CloseBuffers(buffers))
			_, fdErr = unix.FcntlInt(uintptr(receivedData), unix.F_GETFD, 0)
			require.ErrorIs(t, fdErr, unix.EBADF)
		}
		_, fdErr = unix.FcntlInt(uintptr(receivedSecond), unix.F_GETFD, 0)
		require.ErrorIs(t, fdErr, unix.EBADF)
		for _, fd := range []int{data[0], comm[0]} {
			_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			require.NoError(t, err)
		}
	}
}
