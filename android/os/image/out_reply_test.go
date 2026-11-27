package image

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/gsi"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// avbReplyTransport supplies a reply or dispatches to a generated stub.
//
// Example: an AVB reply contains the boolean before the out key.
type avbReplyTransport struct {
	binder.VersionAwareTransport
	reply *parcel.Parcel
	stub  *DynamicSystemServiceStub
}

// ResolveCode selects the fixture's AVB transaction.
//
// Example: both the proxy and stub use the same transaction ordinal.
func (*avbReplyTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return TransactionIDynamicSystemServiceGetAvbPublicKey, nil
}

// ResolveMethodSignature reports no device signature, so the compiled order applies.
func (*avbReplyTransport) ResolveMethodSignature(context.Context, string, string) []string { return nil }

// Transact returns the fixture reply or dispatches the real generated stub.
//
// Example: a generated stub reply tests both sides of the protocol.
func (t *avbReplyTransport) Transact(ctx context.Context, _ uint32, code binder.TransactionCode, _ binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	if t.stub != nil {
		return t.stub.OnTransaction(ctx, code, data)
	}
	return t.reply, nil
}

// avbAbsentService reports an installation without an AVB public key.
//
// Example: the generated stub must encode false before its out argument.
type avbAbsentService struct{ IDynamicSystemService }

// GetAvbPublicKey reports a missing key.
//
// Example: the caller sees false, not the out argument's presence marker.
func (avbAbsentService) GetAvbPublicKey(context.Context, *gsi.AvbPublicKey) (bool, error) {
	return false, nil
}

// TestGetAvbPublicKeyReplyOrder verifies status, boolean, then out parcelable.
//
// Example: an absent key cannot become true because its out object is present.
func TestGetAvbPublicKeyReplyOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, want := range []bool{false, true} {
		reply := parcel.New()
		binder.WriteStatus(reply, nil)
		reply.WriteBool(want)
		reply.WriteInt32(1)
		key := gsi.AvbPublicKey{Bytes: []byte{1, 2, 3}, Sha1: []byte{4}}
		require.NoError(t, key.MarshalParcel(ctx, reply))
		proxy := NewDynamicSystemServiceProxy(binder.NewProxyBinder(&avbReplyTransport{reply: reply}, binder.CallerIdentity{}, 1))
		var gotKey gsi.AvbPublicKey
		got, err := proxy.GetAvbPublicKey(ctx, &gotKey)
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.Equal(t, key, gotKey)
	}
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteBool(false)
	reply.WriteInt32(1)
	proxy := NewDynamicSystemServiceProxy(binder.NewProxyBinder(&avbReplyTransport{reply: reply}, binder.CallerIdentity{}, 1))
	_, err := proxy.GetAvbPublicKey(ctx, &gsi.AvbPublicKey{})
	require.Error(t, err)
	proxy = NewDynamicSystemServiceProxy(binder.NewProxyBinder(&avbReplyTransport{stub: &DynamicSystemServiceStub{Impl: avbAbsentService{}}}, binder.CallerIdentity{}, 1))
	got, err := proxy.GetAvbPublicKey(ctx, &gsi.AvbPublicKey{})
	require.NoError(t, err)
	require.False(t, got)
}
