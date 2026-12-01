package gsi

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// gsiKeyTransport supplies an integer result followed by an out key.
//
// Example: zero means success, not an absent out key.
type gsiKeyTransport struct {
	binder.VersionAwareTransport
	reply *parcel.Parcel
}

// ResolveCode selects the public-key transaction.
//
// Example: the fixture exercises GetAvbPublicKey.
func (*gsiKeyTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return TransactionIGsiServiceGetAvbPublicKey, nil
}

// ResolveMethodSignature reports no device signature, so the compiled order applies.
func (*gsiKeyTransport) ResolveMethodSignature(context.Context, string, string) []string { return nil }

// Transact returns the prepared GSI reply.
//
// Example: the proxy reads the integer before decoding the key.
func (t *gsiKeyTransport) Transact(
	_ context.Context,
	_ uint32,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	return t.reply, nil
}

// TestGetAvbPublicKeyReadsResultFirst verifies the GSI integer reply order.
//
// Example: a presence word of one does not turn a success code into one.
func TestGetAvbPublicKeyReadsResultFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteInt32(0)
	reply.WriteInt32(1)
	key := AvbPublicKey{Bytes: []byte{1, 2, 3}, Sha1: []byte{4}}
	require.NoError(t, key.MarshalParcel(ctx, reply))
	proxy := NewGsiServiceProxy(binder.NewProxyBinder(&gsiKeyTransport{reply: reply}, binder.CallerIdentity{}, 1))
	got, gotKey, err := proxy.GetAvbPublicKey(ctx)
	require.NoError(t, err)
	require.Zero(t, got)
	require.Equal(t, key, gotKey)
}

func (t *gsiKeyTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
