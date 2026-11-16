//go:build android && arm64

package gralloc

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestAHardwareBufferDeviceReadback exercises native allocation, descriptor
// transport, repeated CPU reads, and resource release on the target device.
//
// Example: run on an Android arm64 device to check its native allocator.
func TestAHardwareBufferDeviceReadback(t *testing.T) {
	for _, size := range []struct{ width, height int32 }{{7, 5}, {64, 3}} {
		buffers, err := allocateNativeRGBA(size.width, size.height, 2)
		require.NoError(t, err)
		require.Len(t, buffers, 2)
		t.Cleanup(func() { require.NoError(t, CloseBuffers(buffers)) })
		for _, b := range buffers {
			require.Equal(t, uint32(size.width), b.Width)
			require.Equal(t, uint32(size.height), b.Height)
			require.GreaterOrEqual(t, b.Stride, size.width)
			require.NotEmpty(t, b.Handle.Fds)
			fds := append([]int32(nil), b.Handle.Fds...)
			for _, fd := range fds {
				flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
				require.NoError(t, err)
				require.NotZero(t, flags&unix.FD_CLOEXEC)
			}
			pixels := make([]byte, int(size.width*size.height)*4)
			require.Error(t, CopyRGBAInto(b, pixels[:len(pixels)-1]))
			require.NoError(t, CopyRGBAInto(b, pixels))
			again, err := CopyRGBA(b)
			require.NoError(t, err)
			require.Equal(t, pixels, again)
			require.NoError(t, b.Close())
		}
	}
}
