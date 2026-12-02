package gralloc_test

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/gralloc"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type childField uint8

const (
	mainField childField = iota
	gainField
)

type childOwner struct {
	mode     string
	buffers  [2]*gralloc.Buffer
	receipts [2]int
}

func (o *childOwner) ReleaseFDDecode() error {
	return gralloc.CloseBuffers(o.buffers[:])
}

func (o *childOwner) InstallFDChild(field childField, child gralloc.GraphicBufferChild) error {
	if field > gainField || o.buffers[field] != nil {
		return errors.New("occupied or invalid buffer field")
	}
	o.buffers[field] = child.Buffer()
	return nil
}

func (o *childOwner) DecodeFDs(_ *parcel.Parcel, r parcel.SemanticFDReader) (err error) {
	defer func() {
		if err != nil {
			err = errors.Join(err, o.ReleaseFDDecode())
		}
	}()
	if err = gralloc.ReadGraphicBufferChild(r, mainField, false); err != nil {
		return err
	}
	field := gainField
	if o.mode == "occupied" {
		field = mainField
	}
	if o.mode == "invalid" {
		field = 3
	}
	if err = gralloc.ReadGraphicBufferChild(r, field, false); err != nil {
		return err
	}
	if o.buffers[0].Handle.Fds[0] != int32(o.receipts[0]) || o.buffers[1].Handle.Fds[0] != int32(o.receipts[1]) {
		return errors.New("child stored in wrong buffer field")
	}
	_, err = unix.FcntlInt(uintptr(o.receipts[0]), unix.F_GETFD, 0)
	return err
}

func TestGraphicBufferChildOwnsIndependentReceipts(t *testing.T) {
	for _, mode := range []string{"deliver", "abort", "occupied", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			wire := parcel.New()
			defer func() { require.NoError(t, wire.Recycle()) }()
			var sender, receipts [2]int
			settled := false
			for i := range receipts {
				var pipe [2]int
				require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC))
				defer unix.Close(pipe[0])
				defer unix.Close(pipe[1])
				sender[i] = pipe[0]
				fd, err := unix.FcntlInt(uintptr(pipe[0]), unix.F_DUPFD_CLOEXEC, 0)
				require.NoError(t, err)
				receipts[i] = fd
				defer func() {
					if !settled {
						_ = unix.Close(fd)
					}
				}()
				var raw [52]byte
				binary.LittleEndian.PutUint32(raw[:], 0x47423031)
				binary.LittleEndian.PutUint32(raw[40:], 1)
				wire.WriteInt32(int32(len(raw)))
				wire.WriteInt32(1)
				wire.WriteRawBytes(raw[:])
				wire.WriteFileDescriptor(int32(fd))
			}
			p := parcel.FromReceivedBytes(wire.Data(), wire.Objects())
			scope := p.BeginTypedFDDecode()
			owner := &childOwner{mode: mode, receipts: receipts}
			err := p.DecodeFDSemanticOwner(owner)
			if mode == "deliver" || mode == "abort" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "occupied or invalid")
				require.Nil(t, owner.buffers[1])
			}
			switch mode {
			case "deliver":
				scope.Commit()
			case "abort":
				err = errors.New("ordinary enclosing rejection")
				scope.Finish(&err)
				require.EqualError(t, err, "ordinary enclosing rejection")
			default:
				scope.Finish(&err)
			}
			for _, fd := range receipts {
				if mode != "deliver" {
					_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
					require.ErrorIs(t, err, unix.EBADF)
				}
			}
			require.NoError(t, p.Recycle())
			if mode == "deliver" {
				for _, fd := range receipts {
					_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
					require.NoError(t, err)
				}
				require.NoError(t, owner.ReleaseFDDecode())
			}
			for _, fd := range receipts {
				_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
				require.ErrorIs(t, err, unix.EBADF)
			}
			for _, fd := range sender {
				_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
				require.NoError(t, err)
			}
			settled = true
		})
	}
}
