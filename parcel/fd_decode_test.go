//go:build unix

package parcel

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func fdDecodePipe(t *testing.T) (int32, int32) {
	t.Helper()
	var fds [2]int
	require.NoError(t, unix.Pipe(fds[:]))
	for _, fd := range fds {
		var before unix.Stat_t
		require.NoError(t, unix.Fstat(fd, &before))
		t.Cleanup(func() {
			var after unix.Stat_t
			if unix.Fstat(fd, &after) == nil && before.Dev == after.Dev && before.Ino == after.Ino {
				require.NoError(t, unix.Close(fd))
			}
		})
	}
	return int32(fds[0]), int32(fds[1])
}

func requireDecodeFD(t *testing.T, fd int32, open bool) {
	t.Helper()
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if open {
		require.NoError(t, err)
	} else {
		require.ErrorIs(t, err, unix.EBADF)
	}
}

func TestFDDecodeReceiptCommitAndAbort(t *testing.T) {
	for _, commit := range []bool{false, true} {
		read, write := fdDecodePipe(t)
		encoded := New()
		encoded.WriteFileDescriptor(read)
		encoded.WriteFileDescriptor(write)
		p := FromReceivedBytes(encoded.Data(), encoded.Objects())
		var result error
		root := p.BeginTypedFDDecode()
		child := p.BeginFDDecode()
		got, err := p.ReadTypedFileDescriptor()
		require.NoError(t, err)
		require.Equal(t, read, got)
		child.Commit()
		p.SetPosition(0)
		_, err = p.ReadFileDescriptor()
		require.Error(t, err)
		p.SetPosition(0)
		_, err = p.ReadTypedFileDescriptor()
		require.Error(t, err)
		requireDecodeFD(t, read, true)
		if commit {
			root.Commit()
		} else {
			result = errors.New("later failure")
		}
		root.Finish(&result)
		requireDecodeFD(t, read, commit)
		requireDecodeFD(t, write, true)
		require.NoError(t, p.Recycle())
		requireDecodeFD(t, read, commit)
		requireDecodeFD(t, write, false)
	}
}

func TestFDDecodeGroupsRetainLiveAliases(t *testing.T) {
	read, write := fdDecodePipe(t)
	encoded := New()
	encoded.WriteFileDescriptor(read)
	encoded.WriteFileDescriptor(write)
	p := FromReceivedBytes(encoded.Data(), encoded.Objects())
	root := p.BeginTypedFDDecode()
	first := p.markFDDecode()
	_, err := p.ReadTypedFileDescriptor()
	require.NoError(t, err)
	a := p.groupFDDecode(first)
	copyOfHold := a
	alias, err := a.body.share(p)
	require.NotNil(t, alias)
	require.NoError(t, err)
	require.NoError(t, a.release())
	require.NoError(t, copyOfHold.release())
	requireDecodeFD(t, read, true)
	second := p.markFDDecode()
	_, err = p.ReadTypedFileDescriptor()
	require.NoError(t, err)
	b := p.groupFDDecode(second)
	require.NoError(t, b.release())
	requireDecodeFD(t, write, false)
	require.NoError(t, b.release())
	requireDecodeFD(t, write, false)
	root.Commit()
	require.NoError(t, p.Recycle())
	requireDecodeFD(t, read, true)
	next, err := alias.body.share(p)
	require.NoError(t, err)
	require.Nil(t, next)
}

func TestFDDecodeStrictReceiptAndCommunicationChannel(t *testing.T) {
	read, write := fdDecodePipe(t)
	wire := New()
	wire.WriteInt32(1)
	wire.WriteInt32(1)
	wire.WriteFileDescriptor(read)
	wire.WriteFileDescriptor(write)
	borrowed := FromBytesWithObjects(wire.Data(), wire.Objects())
	root := borrowed.BeginTypedFDDecode()
	got, err := borrowed.ReadTypedParcelFileDescriptor()
	require.Error(t, err)
	require.Equal(t, AbsentFileDescriptor, got)
	root.Finish(&err)
	requireDecodeFD(t, read, true)
	requireDecodeFD(t, write, true)
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	root = p.BeginTypedFDDecode()
	got, err = p.ReadTypedParcelFileDescriptor()
	require.NoError(t, err)
	require.Equal(t, read, got)
	requireDecodeFD(t, write, false)
	requireDecodeFD(t, read, true)
	err = errors.New("later reject")
	root.Finish(&err)
	requireDecodeFD(t, read, false)
	require.NoError(t, p.Recycle())
}

func TestFDDecodeFlatReceiptCannotClaimOffsetOnlyFD(t *testing.T) {
	fd, _ := fdDecodePipe(t)
	wire := New()
	wire.WriteFileDescriptor(fd)
	// Register a valid owned descriptor at coincident FDA metadata, not a flat object.
	binary.LittleEndian.PutUint32(wire.data, uint32(fd))
	p := FromReceivedBytes(wire.Data(), nil, 0)
	binary.LittleEndian.PutUint32(wire.data, uint32(binderTypeFD))
	scope := p.BeginTypedFDDecode()
	_, err := p.ReadTypedFileDescriptor()
	require.Error(t, err)
	scope.Finish(&err)
	requireDecodeFD(t, fd, true)
	require.NoError(t, p.Recycle())
	requireDecodeFD(t, fd, false)
}
