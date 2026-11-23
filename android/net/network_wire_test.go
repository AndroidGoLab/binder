package net

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/binder"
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

// networkCollectionReceiver records the typed elements delivered by either stub.
//
// Example: wire null entries keep their position as zero-valued Networks.
type networkCollectionReceiver struct {
	IVpnManager
	INetworkAgentRegistry
	networks []Network
	called   bool
}

// AsBinder satisfies both interfaces; the fixture invokes stub dispatch directly.
//
// Example: dispatch does not export the receiver as a Binder object.
func (*networkCollectionReceiver) AsBinder() binder.IBinder {
	return nil
}

// SetUnderlyingNetworksForVpn records the VPN array.
//
// Example: a null array is delivered as nil.
func (r *networkCollectionReceiver) SetUnderlyingNetworksForVpn(_ context.Context, networks []Network) (bool, error) {
	r.networks, r.called = networks, true
	return true, nil
}

// SendUnderlyingNetworks records the registry list.
//
// Example: an empty list is non-nil and has zero elements.
func (r *networkCollectionReceiver) SendUnderlyingNetworks(_ context.Context, networks []Network) error {
	r.networks, r.called = networks, true
	return nil
}

// TestNetworkStubTypedElements checks hand-assembled Java collection framing.
//
// Example: the zero element marker does not consume the next element's marker as its NetId.
func TestNetworkStubTypedElements(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		words []int32
		want  []Network
	}{
		{"nil", []int32{-1}, nil},
		{"empty", []int32{0}, []Network{}},
		{"present", []int32{1, 1, 0x01020304}, []Network{{NetId: 0x01020304}}},
		{"null", []int32{1, 0}, []Network{{}}},
		{"mixed", []int32{2, 0, 1, 42}, []Network{{}, {NetId: 42}}},
	} {
		for _, descriptor := range []string{DescriptorIVpnManager, DescriptorINetworkAgentRegistry} {
			t.Run(tc.name+"/"+descriptor, func(t *testing.T) {
				t.Parallel()
				var request parcel.Parcel
				request.WriteInterfaceToken(descriptor)
				for _, word := range tc.words {
					request.WriteInt32(word)
				}
				ctx := context.Background()
				var receiver networkCollectionReceiver
				switch descriptor {
				case DescriptorIVpnManager:
					reply, err := (&VpnManagerStub{Impl: &receiver}).OnTransaction(ctx, TransactionIVpnManagerSetUnderlyingNetworksForVpn, &request)
					require.NoError(t, err)
					require.NotNil(t, reply)
					defer
					// Release the test-owned parcel without hiding an earlier failure.
					//
					// Example: still report close failure after a failed wire assertion.
					func() {
						if err := reply.Recycle(); err != nil {
							t.Errorf("recycling VPN stub reply parcel: %v", err)
						}
					}()
					require.NoError(t, binder.ReadStatus(reply))
				case DescriptorINetworkAgentRegistry:
					reply, err := (&NetworkAgentRegistryStub{Impl: &receiver}).OnTransaction(ctx, TransactionINetworkAgentRegistrySendUnderlyingNetworks, &request)
					require.NoError(t, err)
					require.Nil(t, reply)
				}
				require.True(t, receiver.called)
				require.Equal(t, tc.want, receiver.networks)
				require.Equal(t, len(request.Data()), request.Position())
			})
		}
	}
}
