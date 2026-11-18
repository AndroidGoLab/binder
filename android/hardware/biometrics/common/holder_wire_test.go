package common

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/parcel"
)

// TestFingerprintHolderKeepsFollowingBoolean exercises the generated sized envelope.
//
// Example: a vendor payload is not read as IsHardwareIgnoringTouches.
func TestFingerprintHolderKeepsFollowingBoolean(t *testing.T) {
	t.Parallel()
	var input parcel.Parcel
	header := parcel.WriteParcelableHeader(&input)
	input.WriteInt32(int32(parcel.HolderVINTF))
	input.WriteInt32(4)
	input.WriteInt32(0)
	input.WriteBool(true)
	parcel.WriteParcelableFooter(&input, header)
	end := input.Len()
	input.WriteInt32(456)
	input.SetPosition(0)
	var state OperationStateFingerprintOperationState
	require.NoError(t, state.UnmarshalParcel(&input))
	require.True(t, state.IsHardwareIgnoringTouches)
	require.Equal(t, end, input.Position())
	var output parcel.Parcel
	require.ErrorIs(t, state.MarshalParcel(context.Background(), &output), parcel.ErrIncompleteCodec)
}
