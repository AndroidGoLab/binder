package display

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/view"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// modeTransport captures requests and serves hand-assembled replies.
//
// Example: a zero typed marker clears a display preference.
type modeTransport struct {
	binder.VersionAwareTransport
	request []byte
	reply   *parcel.Parcel
}

// ResolveCode provides a transaction code for the fixture.
//
// Example: the fixture handles the setter and getters through the same transport.
func (*modeTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return TransactionIDisplayManagerSetUserPreferredDisplayMode, nil
}

// ResolveMethodSignature leaves the proxy on its compiled signature.
//
// Example: the setter writes its display ID then its typed argument.
func (*modeTransport) ResolveMethodSignature(context.Context, string, string) []string {
	return nil
}

// Transact saves the request and returns the prepared reply.
//
// Example: inspecting the saved request checks the marker independently of the stub.
func (t *modeTransport) Transact(_ context.Context, _ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
	t.request = append([]byte(nil), p.Data()...)
	return t.reply, nil
}

// TestDisplayModeClearAndPresence checks null framing without decoding an unsupported body.
//
// Example: a present result is distinguishable from a rejected setter argument.
func TestDisplayModeClearAndPresence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	transport := &modeTransport{reply: parcel.New()}
	proxy := NewDisplayManagerProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
	binder.WriteStatus(transport.reply, nil)
	require.NoError(t, proxy.SetUserPreferredDisplayMode(ctx, 7, nil))
	request := transport.request
	require.GreaterOrEqual(t, len(request), 8)
	require.Equal(t, []byte{7, 0, 0, 0, 0, 0, 0, 0}, request[len(request)-8:])
	transport.request = nil
	err := proxy.SetUserPreferredDisplayMode(ctx, 7, &view.DisplayMode{})
	require.ErrorIs(t, err, parcel.ErrIncompleteCodec)
	require.NotErrorIs(t, err, parcel.ErrIncompleteResult)
	require.Nil(t, transport.request)
	for _, getter := range []func(context.Context, int32) (*view.DisplayMode, error){proxy.GetUserPreferredDisplayMode, proxy.GetSystemPreferredDisplayMode} {
		transport.reply = parcel.New()
		binder.WriteStatus(transport.reply, nil)
		transport.reply.WriteInt32(0)
		got, err := getter(ctx, 7)
		require.NoError(t, err)
		require.Nil(t, got)
		transport.reply = parcel.New()
		binder.WriteStatus(transport.reply, nil)
		transport.reply.WriteInt32(1)
		transport.reply.WriteInt32(9)
		transport.reply.WriteInt32(1920)
		transport.reply.WriteInt32(1080)
		transport.reply.WriteFloat32(60)
		transport.reply.WriteFloat32(60)
		transport.reply.WriteInt32(0)
		transport.reply.WriteInt32(0)
		got, err = getter(ctx, 7)
		require.ErrorIs(t, err, parcel.ErrIncompleteResult)
		require.ErrorIs(t, err, parcel.ErrIncompleteCodec)
		require.Nil(t, got)
		transport.reply = parcel.New()
		binder.WriteStatus(transport.reply, parcel.ErrIncompleteCodec)
		transport.reply.WriteInt32(1)
		got, err = getter(ctx, 7)
		require.Error(t, err)
		require.NotErrorIs(t, err, parcel.ErrIncompleteResult)
		require.Nil(t, got)
	}
}
