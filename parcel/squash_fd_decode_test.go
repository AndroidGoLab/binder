package parcel

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

type scopeFDReader struct{}

func (scopeFDReader) ReadUnsquashed(v *scopeFDValue, p *Parcel) error {
	return v.UnmarshalParcel(p)
}

func TestSquashedFDDecodeRetainsOnlyLiveAliases(t *testing.T) {
	var pipe [2]int
	if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(pipe[1])
	wire := New()
	defer wire.Recycle()
	wire.WriteInt32(0)
	wire.WriteFileDescriptor(int32(pipe[0]))
	body := 4
	for range 3 {
		wire.WriteInt32(int32(wire.Len() + 4 - body))
	}
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	defer p.Recycle()
	scope := p.BeginTypedFDDecode()
	defer scope.Commit()
	mark := p.markFDDecode()
	first, err := ReadSquashed[scopeFDValue](p, nil, scopeFDReader{})
	if err != nil {
		t.Fatal(err)
	}
	holder := p.groupFDDecode(mark)
	mark = p.markFDDecode()
	second, err := ReadSquashed[scopeFDValue](p, nil, scopeFDReader{})
	if err != nil || second != first {
		t.Fatalf("shared alias = %p, want %p: %v", second, first, err)
	}
	alias := p.groupFDDecode(mark)
	if err := holder.release(); err != nil {
		t.Fatal(err)
	}
	mark = p.markFDDecode()
	third, err := ReadSquashed[scopeFDValue](p, nil, scopeFDReader{})
	if err != nil || third != first {
		t.Fatalf("alias after discarding original holder = %p: %v", third, err)
	}
	last := p.groupFDDecode(mark)
	if err := alias.release(); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(uintptr(first.FD), unix.F_GETFD, 0); err != nil {
		t.Fatalf("last holder lost its FD: %v", err)
	}
	if err := last.release(); err != nil {
		t.Fatal(err)
	}
	if _, err := unix.FcntlInt(uintptr(first.FD), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
		t.Fatalf("last discard did not close the FD: %v", err)
	}
	if v, err := ReadSquashed[scopeFDValue](p, nil, scopeFDReader{}); err == nil || v != nil {
		t.Fatalf("disposed alias returned %v, %v", v, err)
	}
}
