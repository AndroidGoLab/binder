package gralloc

import (
	"encoding/binary"
	"errors"
	"testing"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// graphicParcel creates a flattened GraphicBuffer header for decoding tests.
//
// Example: create a handle with one descriptor and no integer payload.
func graphicParcel(
	fds int32,
	ints int32,
	data []byte,
) *parcel.Parcel {
	raw := make([]byte, 52+len(data))
	binary.LittleEndian.PutUint32(raw, graphicBufferMagic)
	binary.LittleEndian.PutUint32(raw[40:], uint32(fds))
	binary.LittleEndian.PutUint32(raw[44:], uint32(ints))
	copy(raw[52:], data)
	p := parcel.New()
	p.WriteInt32(int32(len(raw)))
	p.WriteInt32(fds)
	p.WriteRawBytes(raw)
	return p
}

// TestReadGraphicBufferReportsCloseFailure retains errors from partial cleanup.
//
// Example: a repeated received FD causes a second close to report EBADF.
func TestReadGraphicBufferReportsCloseFailure(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	p := graphicParcel(3, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	p.WriteFileDescriptor(int32(fds[0]))
	p = parcel.FromReceivedBytes(p.Data(), p.Objects())
	_, err := ReadGraphicBuffer(p)
	require.ErrorIs(t, err, unix.EBADF)
}

// TestReadGraphicBufferRejectsTruncatedInts checks handle length validation.
//
// Example: reject a header that declares more words than are present.
func TestReadGraphicBufferRejectsTruncatedInts(t *testing.T) {
	p := graphicParcel(0, 2, make([]byte, 4))
	_, err := ReadGraphicBuffer(p)
	require.Error(t, err)
}

// TestReadGraphicBufferClosesPartialFDs checks cleanup after a truncated handle.
//
// Example: a missing second FD closes the first FD already read.
func TestReadGraphicBufferClosesPartialFDs(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	p := graphicParcel(2, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	p = parcel.FromReceivedBytes(p.Data(), p.Objects())
	_, err := ReadGraphicBuffer(p)
	require.Error(t, err)
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}

// TestReadGraphicBufferPreservesBorrowedPartialFD checks failure ownership.
//
// Example: a truncated borrowed parcel must not close the source FD.
func TestReadGraphicBufferPreservesBorrowedPartialFD(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[0])
	defer closeTestFD(t, fds[1])
	p := graphicParcel(2, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	_, err := ReadGraphicBuffer(p)
	require.Error(t, err)
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
}

// TestReadOwnedGraphicBufferDuplicatesBorrowedFD checks independent ownership.
//
// Example: closing a decoded buffer leaves its source descriptor open.
func TestReadOwnedGraphicBufferDuplicatesBorrowedFD(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[0])
	defer closeTestFD(t, fds[1])
	p := graphicParcel(1, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	buf, err := ReadOwnedGraphicBuffer(p)
	require.NoError(t, err)
	require.NotEqual(t, int32(fds[0]), buf.Handle.Fds[0])
	flags, err := unix.FcntlInt(uintptr(buf.Handle.Fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
	require.NotZero(t, flags&unix.FD_CLOEXEC)
	require.NoError(t, buf.Close())
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
}

// TestReadGraphicBufferReturnsBorrowedFD preserves successful legacy reads.
//
// Example: a locally constructed parcel returns its original descriptor.
func TestReadGraphicBufferReturnsBorrowedFD(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[0])
	defer closeTestFD(t, fds[1])
	p := graphicParcel(1, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	buf, err := ReadGraphicBuffer(p)
	require.NoError(t, err)
	require.Equal(t, int32(fds[0]), buf.Handle.Fds[0])
	require.NoError(t, buf.Close())
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
}

// TestReadOwnedGraphicBufferTransfersReceivedFD preserves incoming ownership.
//
// Example: the caller owns the original received FD after closing its parcel.
func TestReadOwnedGraphicBufferTransfersReceivedFD(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	wire := graphicParcel(1, 0, nil)
	wire.WriteFileDescriptor(int32(fds[0]))
	p := parcel.FromReceivedBytes(wire.Data(), wire.Objects())
	buf, err := ReadOwnedGraphicBuffer(p)
	require.NoError(t, err)
	require.Equal(t, int32(fds[0]), buf.Handle.Fds[0])
	require.NoError(t, p.Close())
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
	require.NoError(t, buf.Close())
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}

// TestReadGraphicBufferOwnsReceivedDescriptor checks that the nonduplicating
// decoder retains ownership transferred by a received parcel.
//
// Example: closing either buffer copy closes a received descriptor once.
func TestReadGraphicBufferOwnsReceivedDescriptor(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	wire := graphicParcel(1, 0, nil)
	wire.WriteFileDescriptor(int32(fds[0]))
	p := parcel.FromReceivedBytes(wire.Data(), wire.Objects())
	b, err := ReadGraphicBuffer(p)
	require.NoError(t, err)
	alias := *b
	require.NoError(t, p.Close())
	require.NoError(t, alias.Close())
	require.NoError(t, b.Close())
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}

// TestNewOwnedBufferSharesDescriptorOwnership verifies transfer from an
// external handle is shared across buffer copies.
//
// Example: closing one copy consumes the transferred descriptor once.
func TestNewOwnedBufferSharesDescriptorOwnership(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	b := NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fds[0])}})
	alias := *b
	b.Handle.Fds = []int32{int32(fds[1])}
	require.NoError(t, b.Close())
	_, err := unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
	reused, err := unix.FcntlInt(uintptr(fds[1]), unix.F_DUPFD, fds[0])
	require.NoError(t, err)
	defer closeTestFD(t, reused)
	require.Equal(t, fds[0], reused)
	require.NoError(t, alias.Close())
	_, err = unix.FcntlInt(uintptr(reused), unix.F_GETFD, 0)
	require.NoError(t, err)
}

// TestOwnedBufferAttemptsEveryDescriptor verifies terminal close errors do
// not prevent later descriptors from being consumed.
//
// Example: a stale first descriptor does not leak the remaining descriptor.
func TestOwnedBufferAttemptsEveryDescriptor(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	b := NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fds[0]), int32(fds[1])}})
	alias := *b
	require.NoError(t, unix.Close(fds[0]))
	require.ErrorIs(t, b.Close(), unix.EBADF)
	_, err := unix.FcntlInt(uintptr(fds[1]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
	require.NoError(t, alias.Close())
}

// TestOwnedGraphicBufferAliasCannotRedirectClose verifies ownership is
// independent of mutable public descriptor metadata and shared by copies.
//
// Example: replacing a handle entry cannot close an unrelated descriptor.
func TestOwnedGraphicBufferAliasCannotRedirectClose(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[0])
	defer closeTestFD(t, fds[1])
	p := graphicParcel(1, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	buf, err := ReadOwnedGraphicBuffer(p)
	require.NoError(t, err)
	original := int(buf.Handle.Fds[0])
	alias := *buf
	buf.Handle.Fds[0] = int32(fds[1])
	require.NoError(t, buf.Close())
	_, err = unix.FcntlInt(uintptr(fds[1]), unix.F_GETFD, 0)
	require.NoError(t, err)
	_, err = unix.FcntlInt(uintptr(original), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
	reused, err := unix.FcntlInt(uintptr(fds[0]), unix.F_DUPFD, original)
	require.NoError(t, err)
	defer closeTestFD(t, reused)
	require.Equal(t, original, reused)
	require.NoError(t, alias.Close())
	_, err = unix.FcntlInt(uintptr(reused), unix.F_GETFD, 0)
	require.NoError(t, err)
}

// TestLiteralBufferBorrowsDescriptors verifies that a public literal does not
// acquire ownership of the descriptor numbers supplied in its handle.
//
// Example: a caller retains responsibility for closing borrowed descriptors.
func TestLiteralBufferBorrowsDescriptors(t *testing.T) {
	t.Parallel()
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[0])
	defer closeTestFD(t, fds[1])
	b := &Buffer{Handle: common.NativeHandle{Fds: []int32{int32(fds[0])}}}
	alias := *b
	require.NoError(t, b.Close())
	require.NoError(t, alias.Close())
	_, err := unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
}

// TestReadOwnedGraphicBufferFailurePreservesBorrowedFD checks partial cleanup.
//
// Example: failure after duplicating one FD leaves the parcel's source intact.
func TestReadOwnedGraphicBufferFailurePreservesBorrowedFD(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	sourceOpen := true
	defer // Close the source if an earlier assertion stops the test.
	//
	// Example: a failed decode assertion still releases the test pipe.
	func() {
		if sourceOpen {
			err := unix.Close(fds[0])
			if !errors.Is(err, unix.EBADF) {
				assert.NoError(t, err)
			}
		}
	}()
	defer closeTestFD(t, fds[1])
	p := graphicParcel(2, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	_, err := ReadOwnedGraphicBuffer(p)
	require.Error(t, err)
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
	err = unix.Close(fds[0])
	sourceOpen = false
	require.NoError(t, err)
	_, err = unix.Write(fds[1], []byte{1})
	require.ErrorIs(t, err, unix.EPIPE)
}

// TestReadOwnedGraphicBufferReportsDuplicationFailure preserves the source
// descriptor error when a borrowed handle cannot be duplicated.
//
// Example: a closed borrowed descriptor causes the decode to fail.
func TestReadOwnedGraphicBufferReportsDuplicationFailure(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	p := graphicParcel(1, 0, nil)
	p.WriteFileDescriptor(int32(fds[0]))
	require.NoError(t, unix.Close(fds[0]))
	_, err := ReadOwnedGraphicBuffer(p)
	require.ErrorIs(t, err, unix.EBADF)
	_, err = unix.FcntlInt(uintptr(fds[1]), unix.F_GETFD, 0)
	require.NoError(t, err)
}
