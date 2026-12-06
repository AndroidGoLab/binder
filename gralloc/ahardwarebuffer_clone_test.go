package gralloc

import (
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/android/hardware/common"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// syntheticClone is a cloned AHardwareBuffer reference backed by one descriptor.
// It records its close result because a closed descriptor number may be reused
// at once by parallel tests, so probing the number cannot prove closure.
//
// Example: validateClonedAHB must release a mismatching clone exactly once.
type syntheticClone struct {
	desc        ahbMetadata
	describeErr error
	released    int
	closeErr    error
	fd          int
}

// describe returns the synthetic metadata.
//
// Example: report a stride that differs from the requested buffer.
func (h *syntheticClone) describe() (ahbMetadata, error) { return h.desc, h.describeErr }

// release closes the clone's descriptor and records the result.
//
// Example: validateClonedAHB drops a rejected clone.
func (h *syntheticClone) release() error {
	h.released++
	h.closeErr = unix.Close(h.fd)
	return h.closeErr
}

func TestValidateClonedAHBTransfersOnlyMatchingReference(t *testing.T) {
	t.Parallel()
	want := ahbMetadata{width: 2, height: 3, stride: 4, layers: 1, format: 1, usage: 3}
	for _, tc := range []struct {
		name        string
		mismatch    bool
		describeErr error
	}{
		{name: "valid"}, {name: "mismatch", mismatch: true}, {name: "describe failure", describeErr: errors.New("synthetic describe failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			originals := make([]int, 2)
			require.NoError(t, unix.Pipe2(originals, unix.O_CLOEXEC))
			owner := NewOwnedBuffer(common.NativeHandle{Fds: []int32{int32(originals[0])}})
			t.Cleanup(func() { require.NoError(t, owner.Close()) })
			defer closeTestFD(t, originals[1])
			fd, err := unix.FcntlInt(uintptr(originals[0]), unix.F_DUPFD_CLOEXEC, 0)
			require.NoError(t, err)
			clone := &syntheticClone{desc: want, describeErr: tc.describeErr, fd: fd}
			t.Cleanup(func() {
				if clone.released == 0 {
					require.NoError(t, clone.release())
				}
			})
			if tc.mismatch {
				clone.desc.stride++
			}
			err = validateClonedAHB(clone, want)
			if tc.mismatch || tc.describeErr != nil {
				require.Error(t, err)
				require.Equal(t, 1, clone.released)
			} else {
				require.NoError(t, err)
				require.Zero(t, clone.released)
				_, fdErr := unix.FcntlInt(uintptr(clone.fd), unix.F_GETFD, 0)
				require.NoError(t, fdErr)
				require.NoError(t, clone.release())
				require.Equal(t, 1, clone.released)
			}
			// close succeeded on the clone's own descriptor exactly once.
			require.NoError(t, clone.closeErr)
			for _, fd := range originals {
				_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
				require.NoError(t, err)
			}
			require.NoError(t, owner.Close())
			_, fdErr := unix.FcntlInt(uintptr(originals[1]), unix.F_GETFD, 0)
			require.NoError(t, fdErr)
		})
	}
}
