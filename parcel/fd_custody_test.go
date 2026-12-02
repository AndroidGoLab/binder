//go:build unix

package parcel

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFDCustodyOpenScopeAbortsDuringPanic(t *testing.T) {
	fd, _ := fdDecodePipe(t)
	wire := New()
	wire.WriteFileDescriptor(fd)
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	boom := errors.New("ordinary decoder panic")
	require.PanicsWithValue(t, boom, func() {
		var result error
		scope := p.BeginTypedFDDecode()
		defer scope.Finish(&result)
		got, err := p.ReadTypedFileDescriptor()
		require.NoError(t, err)
		require.Equal(t, fd, got)
		panic(boom)
	})
	requireDecodeFD(t, fd, false)
	require.NoError(t, p.Recycle())
}

func TestFDCustodyStaleCopyCannotAbortNextScope(t *testing.T) {
	fd, _ := fdDecodePipe(t)
	wire := New()
	wire.WriteFileDescriptor(fd)
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	root := p.BeginFDDecode()
	first := p.BeginFDDecode()
	stale := first
	first.Commit()
	second := p.BeginTypedFDDecode()
	got, err := p.ReadTypedFileDescriptor()
	require.NoError(t, err)
	require.Equal(t, fd, got)
	oldErr := errors.New("stale child")
	stale.Finish(&oldErr)
	requireDecodeFD(t, fd, true)
	second.Commit()
	root.Commit()
	require.NoError(t, p.Recycle())
	requireDecodeFD(t, fd, true)
}

func TestFDCustodyNilOwnerLeavesOffsetZeroUnread(t *testing.T) {
	fd, _ := fdDecodePipe(t)
	wire := New()
	wire.WriteFileDescriptor(fd)
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	scope := p.BeginTypedFDDecode()
	require.False(t, p.EnrollFDDecodeRelease(nil))
	scope.Commit()
	requireDecodeFD(t, fd, true)
	require.NoError(t, p.Close())
	requireDecodeFD(t, fd, false)
}

func TestFDCustodyImmediateReadsCannotDetach(t *testing.T) {
	for _, tc := range []struct {
		name string
		pfd  bool
		read func(*Parcel) error
	}{
		{"raw", false, func(p *Parcel) error { _, err := p.ReadFileDescriptor(); return err }},
		{"owned dup", false, func(p *Parcel) error { _, err := p.ReadOwnedFileDescriptor(); return err }},
		{"ownership", false, func(p *Parcel) error { _, _, err := p.ReadFileDescriptorWithOwnership(); return err }},
		{"offset", false, func(p *Parcel) error { _, err := p.TakeReceivedFileDescriptor(0); return err }},
		{"bare semantic raw", false, func(p *Parcel) error { _, err := p.TakeOwnedFileDescriptor(); return err }},
		{"bare semantic ownership", false, func(p *Parcel) error { _, _, err := p.TakeFileDescriptorWithOwnership(); return err }},
		{"pfd", true, func(p *Parcel) error { _, err := p.ReadParcelFileDescriptor(); return err }},
		{"bare semantic pfd", true, func(p *Parcel) error { _, err := p.TakeParcelFileDescriptor(); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fd, _ := fdDecodePipe(t)
			wire := New()
			if tc.pfd {
				wire.WriteParcelFileDescriptor(fd)
			} else {
				wire.WriteFileDescriptor(fd)
			}
			p := FromReceivedBytes(wire.Data(), wire.Objects())
			scope := p.BeginFDDecode() // Standalone received composite, not just generated RPC.
			err := tc.read(p)
			require.Error(t, err)
			require.Zero(t, p.Position())
			if tc.pfd {
				_, err = p.ReadTypedParcelFileDescriptor()
			} else {
				_, err = p.ReadTypedFileDescriptor()
			}
			require.NoError(t, err)
			scope.Finish(&err) // An open scope aborts even with nil error.
			requireDecodeFD(t, fd, false)
			require.NoError(t, p.Recycle())
		})
	}
}

type fdCustodySquash struct{ fd int32 }

func (s *fdCustodySquash) MarshalParcel(_ context.Context, p *Parcel) error {
	skip, err := WriteSquashMarker(p, s)
	if skip || err != nil {
		return err
	}
	p.WriteFileDescriptor(s.fd)
	return nil
}

func (s *fdCustodySquash) UnmarshalParcel(p *Parcel) error {
	fd, err := p.ReadTypedFileDescriptor()
	s.fd = fd
	return err
}

type fdCustodySquashReader struct{}

func (fdCustodySquashReader) ReadUnsquashed(s *fdCustodySquash, p *Parcel) error {
	return s.UnmarshalParcel(p)
}

func TestFDCustodySquashPublishedAcrossRoots(t *testing.T) {
	fd, _ := fdDecodePipe(t)
	wire := New()
	original := &fdCustodySquash{fd: fd}
	wire.EnableSquashing()
	require.NoError(t, original.MarshalParcel(t.Context(), wire))
	require.NoError(t, original.MarshalParcel(t.Context(), wire))
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	value, err := ReadSquashed(p, nil, fdCustodySquashReader{})
	require.NoError(t, err)
	require.Equal(t, fd, value.fd)
	later := p.BeginTypedFDDecode()
	alias, err := ReadSquashed(p, nil, fdCustodySquashReader{})
	require.NoError(t, err)
	require.Same(t, value, alias)
	err = errors.New("later abort")
	later.Finish(&err)
	require.NoError(t, p.Recycle())
	requireDecodeFD(t, fd, true)
}

func TestFDCustodySquashDoesNotPromoteBorrowedValue(t *testing.T) {
	fd, _ := fdDecodePipe(t)
	wire := New()
	original := &fdCustodySquash{fd: fd}
	wire.EnableSquashing()
	require.NoError(t, original.MarshalParcel(t.Context(), wire))
	require.NoError(t, original.MarshalParcel(t.Context(), wire))
	value, err := ReadSquashed(wire, nil, fdCustodySquashReader{})
	require.NoError(t, err)
	require.Equal(t, fd, value.fd)
	later := wire.BeginTypedFDDecode()
	_, err = ReadSquashed(wire, nil, fdCustodySquashReader{})
	require.Error(t, err)
	later.Finish(&err)
	require.NoError(t, wire.Recycle())
	requireDecodeFD(t, fd, true)
}
