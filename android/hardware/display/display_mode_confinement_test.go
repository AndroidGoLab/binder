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

// TestDisplayModeClearAndPresence exercises both display getters and setter framing.
//
// Example: a present mode requires a complete body; a zero marker clears the preference.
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
	transport.reply = parcel.New()
	binder.WriteStatus(transport.reply, nil)
	require.NoError(t, proxy.SetUserPreferredDisplayMode(ctx, 7, &view.DisplayMode{}))
	require.NotEmpty(t, transport.request)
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
		transport.reply.WriteInt32(1)
		transport.reply.WriteFloat32(30)
		transport.reply.WriteInt32(1)
		transport.reply.WriteInt32(2)
		got, err = getter(ctx, 7)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, int32(9), got.ModeId)
		require.Equal(t, []float32{30}, got.AlternativeRefreshRates)
		require.Equal(t, []int32{2}, got.SupportedHdrTypes)
		transport.reply = parcel.New()
		binder.WriteStatus(transport.reply, nil)
		transport.reply.WriteInt32(1)
		got, err = getter(ctx, 7)
		require.Error(t, err)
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

func (t *modeTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
