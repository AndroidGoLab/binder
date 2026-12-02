package parcel

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadHonorsAlignedActiveExtent(t *testing.T) {
	t.Parallel()
	p := FromBytes([]byte{1, 2, 3, 0, 9, 0, 0, 0})
	p.SetReadLimit(3)
	_, err := p.Read(3)
	require.Error(t, err)
	require.Zero(t, p.Position())
	p.SetReadLimit(4)
	got, err := p.Read(3)
	require.NoError(t, err)
	require.Equal(t, []byte{1, 2, 3}, got)
	_, err = p.ReadInt32()
	require.Error(t, err)
	require.Equal(t, 4, p.Position())
	p.SetReadLimit(0)
	follower, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 9, follower)
}

func TestRecycleDropsPreviousPayloadExtent(t *testing.T) {
	t.Parallel()
	p := New()
	p.WriteInt32(1)
	p.WriteInt32(2)
	p.SetReadLimit(4)
	first, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 1, first)
	_, err = p.ReadInt32()
	require.Error(t, err)
	require.Equal(t, 4, p.Position())

	require.NoError(t, p.Recycle())
	p.WriteInt32(11)
	p.WriteInt32(22)
	p.SetPosition(4)
	second, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 22, second)
}

func TestSparseInt32ArrayChecksTagBeforeBody(t *testing.T) {
	t.Parallel()
	p := New()
	entries := []SparseInt32ArrayEntry{{Key: 1}, {Key: 2, Value: []int32{}}, {Key: 3, Value: []int32{7}}}
	require.NoError(t, p.WriteSparseInt32Arrays(t.Context(), entries))
	p.WriteInt32(1)
	p.WriteInt32(4)
	p.WriteInt32(ValInteger)
	p.WriteInt32(9)
	got, err := p.ReadSparseInt32Arrays()
	require.NoError(t, err)
	require.Equal(t, entries, got)
	wantPos := p.Position() + 12
	_, err = p.ReadSparseInt32Arrays()
	require.Error(t, err)
	require.Equal(t, wantPos, p.Position())
	follower, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 9, follower)
}
