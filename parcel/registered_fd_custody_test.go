package parcel_test

import (
	"context"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const publicFDClass = "test.public.FDValue"

type publicFDValue struct {
	FD             int32
	panicAfterRead bool
	immediate      bool
}

func (v *publicFDValue) MarshalParcel(_ context.Context, p *parcel.Parcel) error {
	p.WriteBool(v.immediate)
	p.WriteFileDescriptor(v.FD)
	p.WriteBool(v.panicAfterRead)
	return nil
}
func (v *publicFDValue) UnmarshalParcel(p *parcel.Parcel) error {
	immediate, err := p.ReadBool()
	if err != nil {
		return err
	}
	var fd int32
	if immediate {
		fd, err = p.ReadFileDescriptor()
	} else {
		fd, err = p.ReadTypedFileDescriptor()
	}
	if err != nil {
		return err
	}
	v.FD = fd
	fail, err := p.ReadBool()
	if fail {
		panic("registered decoder panic")
	}
	return err
}

func TestPublicRegisteredFDCustody(t *testing.T) {
	parcel.RegisterParcelableClass[publicFDValue](publicFDClass)
	for _, mode := range []string{"deliver", "late rejection", "byte only", "panic", "creator list", "legacy callback"} {
		t.Run(mode, func(t *testing.T) {
			var pipe [2]int
			require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC))
			defer unix.Close(pipe[1])
			wire := parcel.New()
			defer wire.Recycle()
			ctx := context.Background()
			value := &publicFDValue{FD: int32(pipe[0]), panicAfterRead: mode == "panic", immediate: mode == "legacy callback"}
			if mode == "creator list" {
				require.NoError(t, parcel.WriteJavaCreatorList[publicFDValue](ctx, wire, parcel.ValueCreatorList, publicFDClass, []*publicFDValue{value}))
			} else {
				require.NoError(t, wire.WriteBaseBundle(ctx, &parcel.BaseBundle{Entries: []parcel.BundleEntry{{Key: "fd", Value: parcel.ParcelableValue{Class: publicFDClass, Parcelable: value}}}}))
			}
			var p *parcel.Parcel
			if mode == "byte only" {
				p = parcel.FromBytes(wire.Data())
				defer unix.Close(pipe[0])
			} else {
				p = parcel.FromReceivedBytes(wire.Data(), wire.Objects())
			}
			defer p.Recycle()
			root := p.BeginTypedFDDecode()
			var failed error
			defer root.Finish(&failed)
			switch mode {
			case "panic":
				require.PanicsWithValue(t, "registered decoder panic", func() { func() { defer root.Finish(&failed); _, _ = p.ReadBaseBundle() }() })
			case "creator list":
				values, e := parcel.ReadJavaCreatorList[publicFDValue, *publicFDValue](p, parcel.ValueCreatorList, publicFDClass)
				require.NoError(t, e)
				require.Equal(t, int32(pipe[0]), values[0].FD)
				root.Commit()
				defer unix.Close(pipe[0])
			default:
				bundle, e := p.ReadBaseBundle()
				if mode == "legacy callback" && e == nil {
					defer unix.Close(pipe[0])
				}
				if mode == "byte only" || mode == "legacy callback" {
					require.Error(t, e)
					require.Nil(t, bundle)
					break
				}
				require.NoError(t, e)
				require.Equal(t, int32(pipe[0]), bundle.Entries[0].Value.(parcel.ParcelableValue).Parcelable.(*publicFDValue).FD)
				if mode == "late rejection" {
					failed = errors.New("ordinary enclosing rejection")
					root.Finish(&failed)
				} else {
					root.Commit()
					defer unix.Close(pipe[0])
				}
			}
			_, err := unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
			if mode == "late rejection" || mode == "panic" {
				require.ErrorIs(t, err, unix.EBADF)
			} else {
				require.NoError(t, err)
			}
			_, err = unix.FcntlInt(uintptr(pipe[1]), unix.F_GETFD, 0)
			require.NoError(t, err)
		})
	}
}
