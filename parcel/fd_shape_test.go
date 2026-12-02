//go:build unix

package parcel

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFDCustodyPrivateGroupingCannotCrossScope(t *testing.T) {
	a, _ := fdDecodePipe(t)
	b, _ := fdDecodePipe(t)
	w := New()
	w.WriteFileDescriptor(a)
	w.WriteFileDescriptor(b)
	p := FromReceivedBytes(w.Data(), w.Objects())
	outer := p.BeginTypedFDDecode()
	prior := p.markFDDecode()
	_, err := p.ReadTypedFileDescriptor()
	require.NoError(t, err)
	inner := p.BeginFDDecode()
	_, err = p.ReadTypedFileDescriptor()
	require.NoError(t, err)
	require.Panics(t, func() { p.groupFDDecode(prior) })
	require.Panics(t, outer.Commit)
	outer.Finish(&err)
	requireDecodeFD(t, a, true)
	requireDecodeFD(t, b, true)
	inner.Finish(&err)
	require.NoError(t, err)
	outer.Commit()
	require.NoError(t, p.Recycle())
	requireDecodeFD(t, a, true)
	requireDecodeFD(t, b, false)
}

type custodyFDMapReader struct{}

func (custodyFDMapReader) ReadKey(p *Parcel) (int32, error)   { return p.ReadInt32() }
func (custodyFDMapReader) ReadValue(p *Parcel) (int32, error) { return p.ReadTypedFileDescriptor() }

func TestFDCustodyTypedMapReplacementOwnsLastValue(t *testing.T) {
	a, _ := fdDecodePipe(t)
	b, _ := fdDecodePipe(t)
	w := New()
	w.WriteInt32(1)
	w.WriteFileDescriptor(a)
	w.WriteInt32(1)
	w.WriteFileDescriptor(b)
	p := FromReceivedBytes(w.Data(), w.Objects())
	scope := p.BeginTypedFDDecode()
	got, err := ReadTypedMapEntries(p, 2, custodyFDMapReader{})
	require.NoError(t, err)
	require.Equal(t, map[int32]int32{1: b}, got)
	requireDecodeFD(t, a, false)
	requireDecodeFD(t, b, true)
	scope.Commit()
	require.NoError(t, p.Recycle())
	requireDecodeFD(t, b, true)
}

type custodySquashedMapReader struct{}

func (custodySquashedMapReader) ReadKey(p *Parcel) (int32, error) { return p.ReadInt32() }
func (custodySquashedMapReader) ReadValue(p *Parcel) (*fdCustodySquash, error) {
	return ReadSquashed(p, nil, fdCustodySquashReader{})
}

func TestFDCustodyTypedMapReplacementRetainsSquashedAlias(t *testing.T) {
	fd, _ := fdDecodePipe(t)
	wire := New()
	wire.EnableSquashing()
	original := &fdCustodySquash{fd: fd}
	for _, k := range []int32{1, 1, 2} {
		wire.WriteInt32(k)
		require.NoError(t, original.MarshalParcel(t.Context(), wire))
	}
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	scope := p.BeginTypedFDDecode()
	got, err := ReadTypedMapEntries(p, 3, custodySquashedMapReader{})
	require.NoError(t, err)
	require.Same(t, got[1], got[2])
	requireDecodeFD(t, fd, true)
	scope.Commit()
	require.NoError(t, p.Recycle())
	requireDecodeFD(t, fd, true)
}

const custodyRegisteredClass = "test.custody.SemanticChild"

func (o *custodyChildCase) MarshalParcel(_ context.Context, p *Parcel) error {
	p.WriteString(o.mode)
	p.WriteFileDescriptor(o.child.fd)
	return nil
}

func TestFDCustodyRegisteredSemanticChild(t *testing.T) {
	RegisterParcelableClass[custodyChildCase](custodyRegisteredClass)
	for _, mode := range []string{"deliver", "discard", "missing"} {
		t.Run(mode, func(t *testing.T) {
			fd, _ := fdDecodePipe(t)
			wire := New()
			value := ParcelableValue{Class: custodyRegisteredClass, Parcelable: &custodyChildCase{mode: mode, child: &custodyChildFD{fd: fd}}}
			require.NoError(t, wire.WriteValue(t.Context(), value))
			p := FromReceivedBytes(wire.Data(), wire.Objects())
			got, err := p.ReadValue()
			if mode == "missing" {
				require.Error(t, err)
				requireDecodeFD(t, fd, false)
			} else {
				require.NoError(t, err)
				owner := got.(ParcelableValue).Parcelable.(*custodyChildCase)
				if mode == "deliver" {
					requireDecodeFD(t, fd, true)
					require.NoError(t, owner.ReleaseFDDecode())
				}
				require.Equal(t, 1, owner.child.releases)
				requireDecodeFD(t, fd, false)
			}
			require.NoError(t, p.Recycle())
		})
	}
}

type custodyChildCase struct {
	mode      string
	child     *custodyChildFD
	owned     *custodyChildFD
	foreign   *custodyChildCase
	unsettled *custodyChildFD
}
type custodyChildFD struct {
	fd         int32
	releases   int
	releaseErr error
}

func (o *custodyChildFD) DecodeFDs(_ *Parcel, r SemanticFDReader) error {
	fd, err := r.TakeOwnedFileDescriptor()
	o.fd = fd
	return err
}
func (o *custodyChildFD) ReleaseFDDecode() error {
	o.releases++
	if err := closeFileDescriptor(o.fd); err != nil {
		return err
	}
	return o.releaseErr
}

type custodyChildView struct{ child *custodyChildFD }

func (o *custodyChildFD) FDChildView() custodyChildView { return custodyChildView{child: o} }

type custodyField uint8

const custodyOwnedField custodyField = 1

func (o *custodyChildCase) InstallFDChild(field custodyField, view custodyChildView) error {
	if field != custodyOwnedField || o.owned != nil {
		return errors.New("invalid or occupied owned field")
	}
	o.owned = view.child
	return nil
}

func (o *custodyChildCase) installPending(pending semanticFDChild) error {
	return AdoptFDChild[custodyField, custodyChildView](pending, custodyOwnedField)
}
func (o *custodyChildCase) ReleaseFDDecode() error {
	if o.owned != nil {
		return o.owned.ReleaseFDDecode()
	}
	return nil
}
func (o *custodyChildCase) UnmarshalParcel(p *Parcel) error {
	if o.child == nil {
		mode, err := p.ReadString()
		if err != nil {
			return err
		}
		o.mode = mode
		o.child = &custodyChildFD{}
	}
	return p.DecodeFDSemanticOwner(o)
}
func (o *custodyChildCase) DecodeFDs(p *Parcel, r SemanticFDReader) error {
	if o.mode == "ordinary" {
		return p.DecodeFDSemanticOwner(o.child)
	}
	pending, err := r.DecodeChild(o.child)
	if err != nil {
		return err
	}
	alias := pending
	switch o.mode {
	case "adopt", "deliver", "foreign", "bad field":
		if o.mode == "bad field" {
			return AdoptFDChild[custodyField, custodyChildView](pending, 0)
		}
		installer := o
		if o.foreign != nil {
			installer = o.foreign
		}
		if err := installer.installPending(pending); err != nil {
			return err
		}
		if alias.Discard() == nil {
			return errors.New("copied child remained live")
		}
	case "discard":
		if err := pending.Discard(); err != nil {
			return err
		}
	case "panic":
		panic("parent decode")
	}
	if o.unsettled != nil {
		_, err := r.DecodeChild(o.unsettled)
		return err
	}
	return nil
}

func TestFDCustodyExplicitSemanticChildSettlement(t *testing.T) {
	for _, mode := range []string{"ordinary", "missing", "panic", "adopt", "discard", "deliver", "foreign", "bad field"} {
		t.Run(mode, func(t *testing.T) {
			sender, _ := fdDecodePipe(t)
			fd, err := duplicateFileDescriptor(sender)
			require.NoError(t, err)
			released := false
			t.Cleanup(func() {
				if !released {
					_ = closeFileDescriptor(fd)
				}
			})
			w := New()
			w.WriteFileDescriptor(fd)
			p := FromReceivedBytes(w.Data(), w.Objects())
			scope := p.BeginTypedFDDecode()
			owner := &custodyChildCase{mode: mode, child: &custodyChildFD{}}
			foreign := &custodyChildCase{}
			if mode == "foreign" {
				owner.foreign = foreign
			}
			if mode == "panic" {
				var final error
				require.PanicsWithValue(t, "parent decode", func() { defer scope.Finish(&final); _ = owner.UnmarshalParcel(p) })
				require.NoError(t, final)
			} else {
				err := owner.UnmarshalParcel(p)
				if mode == "ordinary" || mode == "missing" || mode == "bad field" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				if mode == "deliver" {
					scope.Commit()
				} else {
					if mode == "foreign" {
						require.Same(t, owner.child, owner.owned)
						requireDecodeFD(t, fd, true)
						err = errors.New("ordinary outer rejection")
					}
					scope.Finish(&err)
				}
			}
			require.NoError(t, p.Recycle())
			require.Nil(t, foreign.owned)
			requireDecodeFD(t, sender, true)
			switch mode {
			case "ordinary":
				require.Zero(t, owner.child.releases)
				requireDecodeFD(t, fd, false)
			case "deliver":
				require.Zero(t, owner.child.releases)
				requireDecodeFD(t, fd, true)
				require.NoError(t, owner.ReleaseFDDecode())
			default:
				require.Equal(t, 1, owner.child.releases)
				requireDecodeFD(t, fd, false)
			}
			released = true
		})
	}
}

func TestFDCustodyJoinsParentAndPendingCleanupErrors(t *testing.T) {
	parentErr := errors.New("parent cleanup")
	pendingErr := errors.New("pending cleanup")
	owner := &custodyChildCase{
		mode:      "adopt",
		child:     &custodyChildFD{releaseErr: parentErr},
		unsettled: &custodyChildFD{releaseErr: pendingErr},
	}
	wire := New()
	defer func() { require.NoError(t, wire.Recycle()) }()
	sender, _ := fdDecodePipe(t)
	var received [2]int32
	for i := range received {
		fd, err := duplicateFileDescriptor(sender)
		require.NoError(t, err)
		received[i] = fd
		wire.WriteFileDescriptor(fd)
	}
	p := FromReceivedBytes(wire.Data(), wire.Objects())
	defer func() { require.NoError(t, p.Recycle()) }()
	scope := p.BeginTypedFDDecode()
	err := p.DecodeFDSemanticOwner(owner)
	defer scope.Finish(&err)
	require.ErrorContains(t, err, "semantic FD child not adopted or discarded")
	require.ErrorIs(t, err, parentErr)
	require.ErrorIs(t, err, pendingErr)
	var causes interface{ Unwrap() []error }
	require.ErrorAs(t, err, &causes)
	parts := causes.Unwrap()
	require.Len(t, parts, 3)
	require.Same(t, parentErr, parts[1])
	require.Same(t, pendingErr, parts[2])
	require.Equal(t, 1, owner.child.releases)
	require.Equal(t, 1, owner.unsettled.releases)
	for _, fd := range received {
		requireDecodeFD(t, fd, false)
	}
	requireDecodeFD(t, sender, true)
}
