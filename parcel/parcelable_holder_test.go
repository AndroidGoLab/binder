package parcel

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestParcelableHolderKeepsFollowingField verifies the holder's exact boundary.
//
// Example: a skipped extension does not consume a following operation-state flag.
func TestParcelableHolderKeepsFollowingField(t *testing.T) {
	t.Parallel()
	var p Parcel
	p.WriteInt32(int32(HolderVINTF))
	p.WriteInt32(4)
	p.WriteInt32(123)
	p.WriteInt32(1)
	p.SetPosition(0)
	var h ParcelableHolder
	require.NoError(t, h.ReadFrom(&p, HolderVINTF, p.Len()))
	value, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 1, value)
	var output Parcel
	require.ErrorIs(t, h.WriteTo(&output, HolderVINTF), ErrIncompleteCodec)
	require.Zero(t, output.Len())

	p.SetPosition(0)
	require.ErrorIs(t, h.ReadFrom(&p, HolderLocal, p.Len()), ErrHolderStability)
	p.SetPosition(0)
	require.ErrorIs(t, h.ReadFrom(&p, HolderVINTF, 8), ErrHolderSize)

	require.NoError(t, (ParcelableHolder{}).WriteTo(&output, HolderVINTF))
	output.SetPosition(0)
	require.NoError(t, h.ReadFrom(&output, HolderVINTF, output.Len()))
	require.Equal(t, output.Len(), output.Position())
}
