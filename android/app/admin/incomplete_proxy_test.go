package admin

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/android/net"
	sharedconnectivity "github.com/AndroidGoLab/binder/android/net/wifi/sharedconnectivity/service"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// proxyCodecTransport captures the generated request at its transport boundary.
//
// Example: a null ProxyInfo reaches the device-policy transaction.
type proxyCodecTransport struct {
	binder.VersionAwareTransport
	reply *parcel.Parcel
	data  []byte
	calls int
}

// ResolveMethodSignature uses the emitted signature.
//
// Example: the captured request uses the compiled argument order.
func (*proxyCodecTransport) ResolveMethodSignature(
	context.Context,
	string,
	string,
) []string {
	return nil
}

// ResolveCode resolves the one supported transaction.
//
// Example: SetRecommendedGlobalProxy uses its compiled transaction code.
func (*proxyCodecTransport) ResolveCode(
	context.Context,
	string,
	string,
) (binder.TransactionCode, error) {
	return TransactionIDevicePolicyManagerSetRecommendedGlobalProxy, nil
}

// Transact records the original request bytes.
//
// Example: a present unsupported proxy never reaches this method.
func (t *proxyCodecTransport) Transact(
	_ context.Context,
	_ uint32,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	p *parcel.Parcel,
) (*parcel.Parcel, error) {
	t.calls++
	t.data = append(t.data[:0], p.Data()...)
	if t.reply != nil {
		return t.reply, nil
	}
	return nil, context.Canceled
}

// TestRecommendedProxyIncompleteCodec preserves null and rejects incomplete input.
//
// Example: nil clears a proxy; a present ProxyInfo is not encoded as null.
func TestRecommendedProxyIncompleteCodec(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	transport := &proxyCodecTransport{}
	proxy := NewDevicePolicyManagerProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
	var component content.ComponentName
	require.ErrorIs(t, proxy.SetRecommendedGlobalProxy(ctx, component, nil), context.Canceled)
	require.Equal(t, 1, transport.calls)
	wire := parcel.FromBytes(transport.data)
	descriptor, err := wire.ReadInterfaceToken()
	require.NoError(t, err)
	require.Equal(t, DescriptorIDevicePolicyManager, descriptor)
	present, err := wire.ReadInt32()
	require.NoError(t, err)
	require.Equal(t, int32(1), present)
	require.NoError(t, component.UnmarshalParcel(wire))
	marker, err := wire.ReadInt32()
	require.NoError(t, err)
	require.Zero(t, marker)
	require.Equal(t, len(transport.data), wire.Position())
	require.ErrorIs(t, proxy.SetRecommendedGlobalProxy(ctx, component, &net.ProxyInfo{}), parcel.ErrIncompleteCodec)
	require.Equal(t, 1, transport.calls)
}

// TestVpnNetworkUsesCompleteCodec checks all three valid list envelopes.
//
// Example: a nonempty network list carries the Android network ID.
func TestVpnNetworkUsesCompleteCodec(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	transport := &proxyCodecTransport{}
	proxy := net.NewVpnManagerProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
	for _, input := range [][]net.Network{nil, {}, {{NetId: 0x01020304}}} {
		_, err := proxy.SetUnderlyingNetworksForVpn(ctx, input)
		require.ErrorIs(t, err, context.Canceled)
		wire := parcel.FromBytes(transport.data)
		_, err = wire.ReadInterfaceToken()
		require.NoError(t, err)
		count, err := wire.ReadInt32()
		require.NoError(t, err)
		switch {
		case input == nil:
			require.Equal(t, int32(-1), count)
		case len(input) == 0:
			require.Zero(t, count)
		default:
			require.Equal(t, int32(1), count)
			marker, err := wire.ReadInt32()
			require.NoError(t, err)
			require.Equal(t, int32(1), marker)
			require.Equal(t, []byte{4, 3, 2, 1}, transport.data[wire.Position():])
		}
	}
	require.Equal(t, 3, transport.calls)
}

// TestIncompleteReplyAfterStatus checks the incomplete-return error route.
//
// Example: a successful get-settings transaction has an undecodable present value.
func TestIncompleteReplyAfterStatus(t *testing.T) {
	t.Parallel()
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteInt32(1)
	transport := &proxyCodecTransport{reply: reply}
	proxy := sharedconnectivity.NewSharedConnectivityServiceProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
	_, err := proxy.GetSettingsState(context.Background())
	require.ErrorIs(t, err, parcel.ErrIncompleteCodec)
	require.Equal(t, 1, transport.calls)
}

// pacProxyCodecReceiver records null callbacks without requiring unused methods.
//
// Example: the stub dispatches a null ProxyInfo.
type pacProxyCodecReceiver struct {
	net.IPacProxyManager
	calls int
	value *net.ProxyInfo
}

// SetCurrentProxyScriptUrl records the decoded nullable argument.
//
// Example: a nil value clears the configured script.
func (r *pacProxyCodecReceiver) SetCurrentProxyScriptUrl(
	_ context.Context,
	proxy *net.ProxyInfo,
) error {
	r.calls++
	r.value = proxy
	return nil
}

// TestIncompleteStubDispatch rejects a present opaque body before calling the implementation.
//
// Example: null dispatches once; a present ProxyInfo never dispatches.
func TestIncompleteStubDispatch(t *testing.T) {
	t.Parallel()
	receiver := &pacProxyCodecReceiver{}
	stub := &net.PacProxyManagerStub{Impl: receiver}
	for _, marker := range []int32{0, 1} {
		p := parcel.New()
		p.WriteInterfaceToken(net.DescriptorIPacProxyManager)
		p.WriteInt32(marker)
		reply, err := stub.OnTransaction(context.Background(), net.TransactionIPacProxyManagerSetCurrentProxyScriptUrl, p)
		if marker == 0 {
			require.NoError(t, err)
			require.NoError(t, binder.ReadStatus(reply))
			require.NoError(t, reply.Recycle())
		} else {
			require.ErrorIs(t, err, parcel.ErrIncompleteCodec)
		}
		require.NoError(t, p.Recycle())
	}
	require.Equal(t, 1, receiver.calls)
	require.Nil(t, receiver.value)
}

func (t *proxyCodecTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
