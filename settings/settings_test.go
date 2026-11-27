package settings

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/android/os"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// callReplyTransport answers IContentProvider.call with a prepared Bundle.
type callReplyTransport struct {
	binder.VersionAwareTransport
	reply *os.Bundle
}

func (t *callReplyTransport) Transact(ctx context.Context, _ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, _ *parcel.Parcel) (*parcel.Parcel, error) {
	p := parcel.New()
	binder.WriteStatus(p, nil)
	if err := os.WriteBundle(ctx, p, t.reply); err != nil {
		return nil, err
	}
	return p, nil
}

func clientReplying(reply *os.Bundle) *Client {
	remote := binder.NewProxyBinder(&callReplyTransport{reply: reply}, binder.CallerIdentity{}, 1)
	return &Client{provider: content.NewContentProviderProxy(remote)}
}

// TestGet covers a set value, a null reply Bundle and a reply without a
// string "value" (the settings provider's answer for a missing key).
func TestGet(t *testing.T) {
	ctx := context.Background()

	set := &os.Bundle{}
	require.NoError(t, set.Put("value", "600000"))
	value, ok, err := clientReplying(set).Get(ctx, TableSystem, "screen_off_timeout")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "600000", value)

	_, ok, err = clientReplying(nil).Get(ctx, TableSystem, "missing")
	require.NoError(t, err)
	require.False(t, ok)

	unset := &os.Bundle{}
	require.NoError(t, unset.Put("value", nil))
	_, ok, err = clientReplying(unset).Get(ctx, TableSystem, "missing")
	require.NoError(t, err)
	require.False(t, ok)
}
