//go:build android && arm64

package gralloc

import (
	"errors"
	"testing"

	"github.com/go-webgpu/goffi/ffi"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestAHBOwnerUnlockFailureRetainsResources verifies the real owner quarantines
// a locked allocation and its descriptors until a later unlock succeeds.
//
// Example: a frame remains owned after its CPU unlock fails.
func TestAHBOwnerUnlockFailureRetainsResources(t *testing.T) {
	buffers, err := allocateNativeRGBA(8, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	b := buffers[0]
	o := b.native.(*ahbOwner)
	native := &o.handle
	originalLib := native.lib
	ptr := native.ptr
	defer func() {
		native.lib = originalLib
		if err := b.Close(); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	if len(o.fds) == 0 {
		t.Fatal("allocation has no transported descriptors")
	}
	fds := append([]int32(nil), o.fds...)

	libc, err := ffi.LoadLibrary("libc.so")
	if err != nil {
		t.Fatal(err)
	}
	getpid, err := ffi.GetSymbol(libc, "getpid")
	if err != nil {
		t.Fatal(err)
	}
	fakeLib := *originalLib
	fakeLib.unlock.symbol = getpid
	native.lib = &fakeLib
	if err := o.copyInto(make([]byte, 8*8*4)); err == nil {
		t.Fatal("copy accepted failed unlock")
	}
	if !o.locked || o.closed || native.ptr != ptr {
		t.Fatal("failed unlock did not retain the locked allocation")
	}
	if err := b.Close(); err == nil {
		t.Fatal("close accepted failed unlock")
	}
	for _, fd := range fds {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil {
			t.Fatalf("descriptor %d closed before unlock: %v", fd, err)
		}
	}

	native.lib = originalLib
	if err := b.FinishCPUAccess(); err != nil {
		t.Fatalf("retry unlock: %v", err)
	}
	if o.locked {
		t.Fatal("successful retry left allocation locked")
	}
	if err := b.Close(); err != nil {
		t.Fatalf("close after unlock: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	for _, fd := range fds {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
			t.Fatalf("descriptor %d still open after close: %v", fd, err)
		}
	}
}

// TestAHBOwnerCloseInvalidatesOriginalSlots verifies that terminal cleanup
// invalidates the owner's original slots even when the closing view changed.
//
// Example: a resliced handle cannot leave an alias pointing at reused FDs.
func TestAHBOwnerCloseInvalidatesOriginalSlots(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replace bool
		fail    bool
	}{
		{name: "resliced success"},
		{name: "resliced partial failure", fail: true},
		{name: "replaced success", replace: true},
		{name: "replaced partial failure", replace: true, fail: true},
	} {
		t.Run(tc.name, // Check one terminal cleanup and handle-view combination.
			//
			// Example: close after the receiver view has been resliced.
			func(t *testing.T) {
				pipe := make([]int, 2)
				require.NoError(t, unix.Pipe2(pipe, unix.O_CLOEXEC))
				defer closeTestFD(t, pipe[0])
				defer closeTestFD(t, pipe[1])
				buffers, err := allocateNativeRGBA(8, 8, 1)
				require.NoError(t, err)
				b := buffers[0]
				alias := *b
				require.NotEmpty(t, alias.Handle.Fds)
				original := append([]int32(nil), alias.Handle.Fds...)
				if tc.fail {
					require.NoError(t, unix.Close(int(original[0])))
				}
				replacement := []int32{int32(pipe[0])}
				if tc.replace {
					b.Handle.Fds = replacement
				} else {
					b.Handle.Fds = b.Handle.Fds[:0]
				}
				err = b.Close()
				if tc.fail {
					require.ErrorIs(t, err, unix.EBADF)
				} else {
					require.NoError(t, err)
				}
				require.Empty(t, b.Handle.Fds)
				require.Equal(t, int32(pipe[0]), replacement[0])
				for _, fd := range alias.Handle.Fds {
					require.Equal(t, int32(-1), fd)
				}
				for _, fd := range original {
					_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
					require.ErrorIs(t, err, unix.EBADF)
				}
				_, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
				require.NoError(t, err)
				reused, err := unix.FcntlInt(uintptr(pipe[1]), unix.F_DUPFD, int(original[0]))
				require.NoError(t, err)
				defer closeTestFD(t, reused)
				require.Equal(t, int(original[0]), reused)
				require.NoError(t, alias.Close())
				_, err = unix.FcntlInt(uintptr(reused), unix.F_GETFD, 0)
				require.NoError(t, err)
			})
	}
}

// TestAHBOwnerIgnoresMutatedDescriptorMetadata verifies that changing a
// public handle entry cannot redirect native resource release.
//
// Example: an unrelated replacement descriptor stays open after buffer close.
func TestAHBOwnerIgnoresMutatedDescriptorMetadata(t *testing.T) {
	pipe := make([]int, 2)
	require.NoError(t, unix.Pipe2(pipe, unix.O_CLOEXEC))
	defer closeTestFD(t, pipe[0])
	defer closeTestFD(t, pipe[1])
	buffers, err := allocateNativeRGBA(8, 8, 1)
	require.NoError(t, err)
	b := buffers[0]
	require.NotEmpty(t, b.Handle.Fds)
	original := int(b.Handle.Fds[0])
	b.Handle.Fds[0] = int32(pipe[0])
	require.NoError(t, b.Close())
	_, err = unix.FcntlInt(uintptr(original), unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
	_, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
}

// TestAHBOwnerReleaseDispatchFailureRetainsResources verifies retry after a
// release call fails before dispatch.
//
// Example: restore the release entry point and close the allocation.
func TestAHBOwnerReleaseDispatchFailureRetainsResources(t *testing.T) {
	t.Parallel()
	buffers, err := allocateNativeRGBA(8, 8, 1)
	require.NoError(t, err)
	b := buffers[0]
	o := b.native.(*ahbOwner)
	native := &o.handle
	originalLib := native.lib
	defer // Restore the native entry point and release any retained allocation.
	//
	// Example: clean up even if a retry assertion fails.
	func() {
		native.lib = originalLib
		if err := b.Close(); err != nil {
			t.Errorf("cleanup buffer: %v", err)
		}
	}()
	ptr := native.ptr
	fds := append([]int32(nil), o.fds...)
	require.NotEmpty(t, fds)
	fakeLib := *originalLib
	fakeLib.release.symbol = nil
	native.lib = &fakeLib
	require.Error(t, b.Close())
	require.Equal(t, ptr, native.ptr)
	require.Equal(t, fds, o.fds)
	require.Equal(t, fds, b.Handle.Fds)
	for _, fd := range fds {
		_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		require.NoError(t, err)
	}
	native.lib = originalLib
	require.NoError(t, b.Close())
}
