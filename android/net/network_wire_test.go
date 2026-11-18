package net

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/parcel"
)

// TestNetworkJavaWireCodec proves the admitted writeToParcel layout.
//
// Example: NetId 0x01020304 is exactly four bytes, not an AIDL sized struct.
func TestNetworkJavaWireCodec(t *testing.T) {
	t.Parallel()
	var output parcel.Parcel
	require.NoError(t, (&Network{NetId: 0x01020304}).MarshalParcel(context.Background(), &output))
	require.Equal(t, []byte{4, 3, 2, 1}, output.Data())
	output.SetPosition(0)
	var decoded Network
	require.NoError(t, decoded.UnmarshalParcel(&output))
	require.EqualValues(t, 0x01020304, decoded.NetId)
	var truncated parcel.Parcel
	require.Error(t, decoded.UnmarshalParcel(&truncated))
}
