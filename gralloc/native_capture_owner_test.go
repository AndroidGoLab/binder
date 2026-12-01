package gralloc

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type captureCloneFixture struct {
	originals, view  []int32
	clone            *syntheticClone
	finishes, closes int
}

func (f *captureCloneFixture) copyInto([]byte) error { return nil }
func (f *captureCloneFixture) flattened() []byte     { return nil }
func (f *captureCloneFixture) finish() error         { f.finishes++; return nil }
func (f *captureCloneFixture) close() (bool, error) {
	f.closes++
	var errs []error
	errs = append(errs, f.clone.release())
	for _, fd := range f.originals {
		errs = append(errs, unix.Close(int(fd)))
	}
	for i := range f.view {
		f.view[i] = -1
	}
	return true, errors.Join(errs...)
}

func TestCaptureNativeOwnerCommitAndRollback(t *testing.T) {
	for _, mode := range []string{"acquisition failure", "late rejection", "success"} {
		t.Run(mode, func(t *testing.T) {
			pipe := make([]int, 2)
			require.NoError(t, unix.Pipe2(pipe, unix.O_CLOEXEC))
			defer closeTestFD(t, pipe[0])
			defer closeTestFD(t, pipe[1])
			p := parcel.New()
			defer func() { require.NoError(t, p.Recycle()) }()
			raw := make([]byte, ahbMetadataHeaderSize)
			for off, value := range map[int]uint32{0: graphicBufferMagic, 4: 2, 8: 3, 12: 4, 16: 1, 20: 1, 24: 3, 40: 1} {
				binary.LittleEndian.PutUint32(raw[off:], value)
			}
			p.WriteInt32(int32(len(raw)))
			p.WriteInt32(1)
			p.WriteRawBytes(raw)
			p.WriteFileDescriptor(int32(pipe[0]))
			p.SetPosition(0)
			b, err := ReadOwnedNativeGraphicBuffer(p)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, b.Close()) })
			original := int(b.Handle.Fds[0])
			var acquired *captureCloneFixture
			importCalls := 0
			importer := func(raw []byte, fds []int32, view []int32) (nativeBuffer, error) {
				importCalls++
				require.Equal(t, []int32{int32(original)}, fds)
				if mode == "acquisition failure" {
					return nil, errors.New("synthetic acquisition failure")
				}
				want, err := decodeAHBMetadata(raw, len(fds))
				require.NoError(t, err)
				dup, err := unix.FcntlInt(uintptr(original), unix.F_DUPFD_CLOEXEC, 0)
				require.NoError(t, err)
				acquired = &captureCloneFixture{originals: fds, view: view, clone: &syntheticClone{desc: want, fd: dup}}
				t.Cleanup(func() {
					if acquired.clone.released == 0 {
						require.NoError(t, acquired.clone.release())
					}
				})
				if mode == "late rejection" {
					acquired.clone.desc.stride++
				}
				if err := validateClonedAHB(acquired.clone, want); err != nil {
					return nil, err
				}
				return acquired, nil
			}
			native, err := b.captureNativeForRGBA(importer)
			require.Equal(t, 1, importCalls)
			_, fdErr := unix.FcntlInt(uintptr(original), unix.F_GETFD, 0)
			require.NoError(t, fdErr)
			if mode == "success" {
				require.NoError(t, err)
				require.Same(t, acquired, native)
				again, err := b.captureNativeForRGBA(importer)
				require.NoError(t, err)
				require.Same(t, acquired, again)
				require.Equal(t, 1, importCalls)
				require.Zero(t, acquired.clone.released)
			} else {
				require.Error(t, err)
				require.Nil(t, native)
			}
			require.NoError(t, b.FinishCPUAccess())
			if mode == "success" {
				require.Equal(t, 1, acquired.finishes)
				require.Zero(t, acquired.clone.released)
			}
			require.NoError(t, b.Close())
			_, fdErr = unix.FcntlInt(uintptr(original), unix.F_GETFD, 0)
			require.ErrorIs(t, fdErr, unix.EBADF)
			reused, fdErr := unix.FcntlInt(uintptr(pipe[1]), unix.F_DUPFD_CLOEXEC, original)
			require.NoError(t, fdErr)
			defer closeTestFD(t, reused)
			require.Equal(t, original, reused)
			require.NoError(t, b.Close())
			for _, fd := range []int{reused, pipe[0], pipe[1]} {
				_, fdErr := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
				require.NoError(t, fdErr)
			}
			if acquired != nil {
				require.Equal(t, 1, acquired.clone.released)
				if mode == "success" {
					require.Equal(t, 1, acquired.closes)
				} else {
					require.Zero(t, acquired.closes)
				}
			}
		})
	}
}
