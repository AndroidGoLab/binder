//go:build unix

package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestTCPRejectsObjectRequestWithoutRetiring(t *testing.T) {
	var pipe [2]int
	require.NoError(t, unix.Pipe(pipe[:]))
	defer unix.Close(pipe[0])
	defer unix.Close(pipe[1])
	request := parcel.New()
	defer request.Recycle()
	request.WriteFileDescriptor(int32(pipe[0]))
	original := bytes.Clone(request.Data())
	var response bytes.Buffer
	require.NoError(t, WriteResponse(&response, 0, []byte{7}))
	conn := &deadlineRetirementConn{replies: &response}
	rt := &RemoteTransport{conn: conn}
	reply, err := rt.Transact(t.Context(), "test.IService", 1, 0, request)
	defer func() {
		if reply != nil {
			require.NoError(t, reply.Recycle())
		}
	}()
	require.ErrorContains(t, err, "cannot transfer Binder objects or file descriptors")
	require.Nil(t, reply)
	require.Equal(t, original, request.Data())
	require.Equal(t, []uint64{0}, request.Objects())
	require.Zero(t, conn.reads)
	require.Zero(t, conn.writes)
	require.Zero(t, conn.closes)
	require.Zero(t, conn.deadlines)
	_, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
	for _, api := range []int{29, 34} {
		var response bytes.Buffer
		require.NoError(t, WriteResponse(&response, 0, []byte{7}))
		conn.replies = &response
		inert := parcel.New()
		if api == 29 {
			inert.WriteNullStrongBinderLegacy()
		} else {
			inert.WriteNullStrongBinder()
		}
		reply, err := rt.Transact(t.Context(), "test.IService", 1, 0, inert)
		require.NoError(t, err)
		require.Equal(t, []byte{7}, reply.Data())
		require.NoError(t, reply.Recycle())
		require.NoError(t, inert.Recycle())
	}
	require.Equal(t, 2, conn.writes)
}

type tcpReplyBinder struct {
	binder.IBinder
	reply *parcel.Parcel
}

func (b *tcpReplyBinder) Transact(context.Context, binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error) {
	p := b.reply
	b.reply = nil
	if p != nil {
		return p, nil
	}
	return parcel.FromBytes([]byte{7}), nil
}

func TestTCPDaemonRejectsOwnedDescriptorReply(t *testing.T) {
	for _, layout := range []string{"object", "offset-only"} {
		t.Run(layout, func(t *testing.T) {
			var pipe [2]int
			require.NoError(t, unix.Pipe(pipe[:]))
			defer unix.Close(pipe[1])
			var owned *parcel.Parcel
			if layout == "object" {
				p := parcel.New()
				p.WriteFileDescriptor(int32(pipe[0]))
				owned = parcel.FromReceivedBytes(p.Data(), p.Objects())
				defer p.Recycle()
			} else {
				data := binary.LittleEndian.AppendUint32(nil, uint32(pipe[0]))
				owned = parcel.FromReceivedBytes(data, nil, 0)
			}
			t.Cleanup(func() { require.NoError(t, owned.Recycle()) })
			const d = "test.IService"
			daemon := &Daemon{descriptorCache: map[string]binder.IBinder{d: &tcpReplyBinder{reply: owned}}}
			var frames bytes.Buffer
			data, status := daemon.executeTransaction(t.Context(), d, 1, 0, nil)
			_, err := unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
			require.ErrorIs(t, err, unix.EBADF)
			require.EqualValues(t, statusTransactFailed, status)
			require.Empty(t, data)
			require.NoError(t, WriteResponse(&frames, status, data))
			data, status = daemon.executeTransaction(t.Context(), d, 1, 0, nil)
			require.EqualValues(t, 0, status)
			require.NoError(t, WriteResponse(&frames, status, data))
			conn := &deadlineRetirementConn{replies: &frames}
			rt := &RemoteTransport{conn: conn}
			reply, err := rt.Transact(t.Context(), d, 1, 0, nil)
			require.ErrorAs(t, err, new(*TransactError))
			require.Nil(t, reply)
			reply, err = rt.Transact(t.Context(), d, 1, 0, nil)
			require.NoError(t, err)
			require.Equal(t, []byte{7}, reply.Data())
			require.NoError(t, reply.Recycle())
			require.Zero(t, conn.closes)
		})
	}
}
