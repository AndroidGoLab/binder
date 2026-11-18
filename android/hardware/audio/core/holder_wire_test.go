package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/parcel"
)

// TestVendorParameterHolderPreservesID skips an extension without dropping the parent.
//
// Example: a vendor-defined payload still leaves its parameter identifier readable.
func TestVendorParameterHolderPreservesID(t *testing.T) {
	t.Parallel()
	var input parcel.Parcel
	header := parcel.WriteParcelableHeader(&input)
	input.WriteString16("vendor-id")
	input.WriteInt32(int32(parcel.HolderVINTF))
	input.WriteInt32(4)
	input.WriteInt32(123)
	parcel.WriteParcelableFooter(&input, header)
	end := input.Len()
	input.WriteInt32(456)
	input.SetPosition(0)
	var decoded VendorParameter
	require.NoError(t, decoded.UnmarshalParcel(&input))
	require.Equal(t, "vendor-id", decoded.Id)
	require.Equal(t, end, input.Position())
	var output parcel.Parcel
	require.ErrorIs(t, decoded.MarshalParcel(context.Background(), &output), parcel.ErrIncompleteCodec)

	var fresh parcel.Parcel
	require.NoError(t, (&VendorParameter{Id: "vendor-id"}).MarshalParcel(context.Background(), &fresh))
	fresh.SetPosition(0)
	end, err := parcel.ReadParcelableHeader(&fresh)
	require.NoError(t, err)
	id, err := fresh.ReadString16()
	require.NoError(t, err)
	require.Equal(t, "vendor-id", id)
	stability, err := fresh.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, parcel.HolderVINTF, stability)
	size, err := fresh.ReadInt32()
	require.NoError(t, err)
	require.Zero(t, size)
	require.Equal(t, end, fresh.Position())
}
