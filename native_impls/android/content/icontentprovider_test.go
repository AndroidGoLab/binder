package content

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/android/os"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// providerCallTransport records the call request and returns a prepared reply.
type providerCallTransport struct {
	binder.VersionAwareTransport
	code    binder.TransactionCode
	request []byte
	reply   *parcel.Parcel
}

func (t *providerCallTransport) Transact(
	_ context.Context,
	_ uint32,
	code binder.TransactionCode,
	_ binder.TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	t.code = code
	t.request = append([]byte(nil), data.Data()...)
	return t.reply, nil
}

// TestContentProviderCallWire checks the ContentProviderNative CALL_TRANSACTION
// request layout and the reply Bundle decode.
func TestContentProviderCallWire(t *testing.T) {
	ctx := context.Background()
	result := &os.Bundle{}
	result.Put("value", parcel.StringValue("600000"))
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	require.NoError(t, reply.WriteBaseBundle(ctx, result))

	transport := &providerCallTransport{reply: reply}
	proxy := NewContentProviderProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
	// Next stays nil: the non-@nullable parcelable field is sent as empty.
	attr := AttributionSourceState{Uid: 2000, PackageName: "com.android.shell"}
	arg := "screen_off_timeout"
	got, err := proxy.Call(ctx, attr, "settings", "GET_system", &arg, nil)
	require.NoError(t, err)
	value, ok := got.Get("value")
	require.True(t, ok)
	require.Equal(t, parcel.StringValue("600000"), value)

	require.Equal(t, binder.FirstCallTransaction+20, transport.code)
	body := parcel.New()
	require.NoError(t, attr.MarshalParcel(ctx, body))
	// Next is the last field; its length word must be 0, not null (-1).
	require.Equal(t, uint32(0), binary.LittleEndian.Uint32(body.Data()[len(body.Data())-4:]))
	body.WriteString16("settings")
	body.WriteString16("GET_system")
	body.WriteString16(arg)
	body.WriteInt32(-1) // null extras
	require.Greater(t, len(transport.request), len(body.Data()), "request lacks the interface token")
	require.True(t, bytes.HasSuffix(transport.request, body.Data()),
		"request body mismatch:\n got %x\nwant suffix %x", transport.request, body.Data())

	// A null reply Bundle decodes as nil.
	nullReply := parcel.New()
	binder.WriteStatus(nullReply, nil)
	nullReply.WriteInt32(-1)
	transport.reply = nullReply
	got, err = proxy.Call(ctx, attr, "settings", "GET_system", &arg, nil)
	require.NoError(t, err)
	require.Nil(t, got)
}
