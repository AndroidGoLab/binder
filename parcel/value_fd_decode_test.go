package parcel

import (
	"context"
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

const scopeFDClass = "test.scope.OwnedFD"

type scopeFDValue struct{ FD int32 }

func (v *scopeFDValue) MarshalParcel(_ context.Context, p *Parcel) error {
	p.WriteFileDescriptor(v.FD)
	return nil
}

func (v *scopeFDValue) UnmarshalParcel(p *Parcel) error {
	var fd int32
	var err error
	if typed, ok := interface{}(p).(interface{ ReadTypedFileDescriptor() (int32, error) }); ok {
		fd, err = typed.ReadTypedFileDescriptor()
	} else {
		fd, err = p.ReadFileDescriptor()
	}
	if err == nil {
		v.FD = fd
	}
	return err
}

func TestDynamicFDDecodeDeliveryAndDiscard(t *testing.T) {
	RegisterParcelableClass[scopeFDValue](scopeFDClass)
	for _, mode := range []string{"deliver", "discard", "late failure"} {
		var pipe [2]int
		if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		wire := New()
		list := ListValue{ParcelableValue{Class: scopeFDClass, Parcelable: &scopeFDValue{FD: int32(pipe[0])}}}
		if mode == "late failure" {
			var tail Value = NullValue{}
			for range maxValueDepth + 2 {
				tail = ListValue{tail}
			}
			list = append(list, tail)
		}
		err := wire.WriteValue(context.Background(), list)
		if err != nil {
			t.Fatal(err)
		}
		p := FromReceivedBytes(wire.Data(), wire.Objects())
		switch mode {
		case "discard":
			if _, err := p.ReadValueSpan(); err != nil {
				t.Fatal(err)
			}
		case "late failure":
			if _, err := p.ReadValue(); err == nil {
				t.Fatal("late child unexpectedly decoded")
			}
		default:
			v, err := p.ReadValue()
			if err != nil {
				t.Fatal(err)
			}
			if got := v.(ListValue)[0].(ParcelableValue).Parcelable.(*scopeFDValue).FD; got != int32(pipe[0]) {
				t.Fatalf("delivered %d instead of %d", got, pipe[0])
			}
		}
		_, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
		if mode != "deliver" && !errors.Is(err, unix.EBADF) {
			t.Fatalf("discarded fd remains open: %v", err)
		}
		if mode == "deliver" && err != nil {
			t.Fatalf("delivered fd is unusable: %v", err)
		}
		if err := p.Recycle(); err != nil {
			t.Fatal(err)
		}
		if err := wire.Recycle(); err != nil {
			t.Fatal(err)
		}
		if mode == "deliver" {
			if err := unix.Close(pipe[0]); err != nil {
				t.Fatal(err)
			}
		}
		if err := unix.Close(pipe[1]); err != nil {
			t.Fatal(err)
		}
	}
}
