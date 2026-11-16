package gralloc

import (
	"os"
	"testing"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestBufferMappingSharedAcrossCopies checks that copies share one mapping.
//
// Example: unmapping an alias makes the original's view unavailable.
func TestBufferMappingSharedAcrossCopies(t *testing.T) {
	t.Parallel()
	file, err := os.CreateTemp(t.TempDir(), "mapping")
	require.NoError(t, err)
	t.Cleanup(
		// Close the temporary file after both aliases have released the mapping.
		//
		// Example: release the backing file at the end of the test.
		func() { require.NoError(t, file.Close()) },
	)
	require.NoError(t, file.Truncate(4096))
	fd := int32(file.Fd())
	b := &Buffer{owner: &bufferOwner{handleFDs: []int32{fd}}, Handle: common.NativeHandle{Fds: []int32{fd}}, Width: 1, Height: 1, Format: 1}
	alias := *b
	b.Handle.Fds[0] = -1
	require.NoError(t, b.Mmap())
	require.NotEmpty(t, alias.MappedData())
	require.NoError(t, alias.Mmap())
	require.NoError(t, alias.Munmap())
	require.Nil(t, b.MappedData())
	require.NoError(t, b.Munmap())
	_, err = file.Stat()
	require.NoError(t, err)
}

// TestBufferMunmapFailureRetainsMapping checks failed unmap remains retryable.
//
// Example: an invalid mapping cannot be discarded before successful release.
func TestBufferMunmapFailureRetainsMapping(t *testing.T) {
	t.Parallel()
	b := &Buffer{owner: &bufferOwner{mapping: bufferMapping{full: []byte{1}, data: []byte{1}}}}
	require.Error(t, b.Munmap())
	require.NotEmpty(t, b.MappedData())
}

// TestBufferCloseRetainsDescriptorUntilMappingReleased verifies cleanup order
// and retry after an unmap failure.
//
// Example: a failed unmap leaves the descriptor available for a later close.
func TestBufferCloseRetainsDescriptorUntilMappingReleased(t *testing.T) {
	fd, err := unix.MemfdCreate("mapping-retry", unix.MFD_CLOEXEC)
	require.NoError(t, err)
	require.NoError(t, unix.Ftruncate(fd, 4096))
	b := NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fd)}})
	b.Width, b.Height, b.Format = 1, 1, 1
	require.NoError(t, b.Mmap())
	full := b.owner.mapping.full
	b.owner.mapping.full = full[1:]
	require.Error(t, b.Close())
	_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	require.NoError(t, err)
	b.owner.mapping.full = full
	require.NoError(t, b.Close())
	_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}

// TestBufferCleanupRetainsFailedSync checks that a failed end-sync remains owned.
//
// Example: an unresolved DMA-BUF ioctl prevents descriptor release.
func TestBufferCleanupRetainsFailedSync(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	b := NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fds[0])}})
	b.owner.mapping = bufferMapping{synced: true, syncFD: -1}
	require.ErrorIs(t, b.Close(), unix.EBADF)
	require.ErrorIs(t, b.Close(), unix.EBADF)
	_, err := unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
	require.True(t, b.owner.mapping.synced)
	b.owner.mapping.synced = false
	require.NoError(t, b.Close())
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}

// TestBufferCleanupRetainsFailedClaim checks that an ambiguous unclaim is retained.
//
// Example: an unclaim failure cannot authorize descriptor closure.
func TestBufferCleanupRetainsFailedClaim(t *testing.T) {
	fds := make([]int, 2)
	require.NoError(t, unix.Pipe(fds))
	defer closeTestFD(t, fds[1])
	b := NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(fds[0])}})
	b.owner.mapping = bufferMapping{goldfishClaimed: true, goldfishFD: -1}
	require.ErrorIs(t, b.Close(), unix.EBADF)
	require.ErrorIs(t, b.Close(), unix.EBADF)
	_, err := unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
	require.True(t, b.owner.mapping.goldfishClaimed)
	b.owner.mapping.goldfishClaimed = false
	require.NoError(t, b.Close())
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
}
