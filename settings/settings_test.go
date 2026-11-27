package settings

import (
	"bytes"
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/android/os"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// callReplyTransport answers IContentProvider.call with a prepared Bundle
// and records the request.
type callReplyTransport struct {
	binder.VersionAwareTransport
	reply   *os.Bundle
	request []byte
}

func (t *callReplyTransport) Transact(ctx context.Context, _ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	t.request = append([]byte(nil), data.Data()...)
	p := parcel.New()
	binder.WriteStatus(p, nil)
	if err := p.WriteBaseBundle(ctx, t.reply); err != nil {
		return nil, err
	}
	return p, nil
}

func clientReplying(reply *os.Bundle) (*Client, *callReplyTransport) {
	transport := &callReplyTransport{reply: reply}
	remote := binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1)
	return &Client{provider: content.NewContentProviderProxy(remote)}, transport
}

// utf16 is s as String16 bytes, for finding it in a request.
func utf16(s string) []byte {
	p := parcel.New()
	p.WriteString16(s)
	return p.Data()[4 : 4+2*len(s)]
}

// TestList decodes SettingsProvider's LIST_<table> reply: an ArrayList of
// "name=value" lines under "result_settings_list".
func TestList(t *testing.T) {
	ctx := context.Background()

	reply := &os.Bundle{}
	reply.Put("result_settings_list", parcel.ListValue{
		parcel.StringValue("screen_off_timeout=600000"),
		parcel.StringValue("empty="),
		parcel.StringValue("unset=null"),
		parcel.StringValue("eq=a=b"),
	})
	client, transport := clientReplying(reply)
	got, err := client.List(ctx, TableSystem)
	require.NoError(t, err)
	require.Equal(t, []Setting{
		{Name: "screen_off_timeout", Value: "600000"},
		{Name: "empty", Value: ""},
		{Name: "unset", Value: "null"},
		{Name: "eq", Value: "a=b"},
	}, got)
	require.Contains(t, string(transport.request), string(utf16("LIST_system")))

	for name, bad := range map[string]parcel.Value{
		"no equals":  parcel.ListValue{parcel.StringValue("novalue")},
		"non-string": parcel.ListValue{parcel.IntValue(1)},
		"not a list": parcel.StringValue("x"),
	} {
		reply := &os.Bundle{}
		reply.Put("result_settings_list", bad)
		client, _ := clientReplying(reply)
		_, err := client.List(ctx, TableSystem)
		require.Error(t, err, name)
	}
	client, _ = clientReplying(nil)
	_, err = client.List(ctx, TableSystem)
	require.Error(t, err)
}

// TestGet covers a set value, a null reply Bundle and a reply without a
// string "value" (the settings provider's answer for a missing key).
func TestGet(t *testing.T) {
	ctx := context.Background()

	set := &os.Bundle{}
	set.Put("value", parcel.StringValue("600000"))
	client, _ := clientReplying(set)
	value, ok, err := client.Get(ctx, TableSystem, "screen_off_timeout")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "600000", value)

	client, _ = clientReplying(nil)
	_, ok, err = client.Get(ctx, TableSystem, "missing")
	require.NoError(t, err)
	require.False(t, ok)

	unset := &os.Bundle{}
	unset.Put("value", parcel.NullValue{})
	client, _ = clientReplying(unset)
	_, ok, err = client.Get(ctx, TableSystem, "missing")
	require.NoError(t, err)
	require.False(t, ok)
}

// TestAttributionFromIdentity checks the provider sees the caller identity of
// the binder connection, not this process's uid guessed into a package.
func TestAttributionFromIdentity(t *testing.T) {
	ctx := context.Background()
	reply := &os.Bundle{}
	reply.Put("value", parcel.StringValue("1"))
	client, transport := clientReplying(reply)
	client.identity = binder.CallerIdentity{UID: 1234567, PID: 4321, PackageName: "com.example.attribution"}
	_, _, err := client.Get(ctx, TableSystem, "k")
	require.NoError(t, err)

	uid := parcel.New()
	uid.WriteInt32(1234567)
	require.True(t, bytes.Contains(transport.request, uid.Data()), "request lacks the identity's uid")
	require.True(t, bytes.Contains(transport.request, utf16("com.example.attribution")), "request lacks the identity's package")
}

// TestTokenBinderRejectsTransactions checks the client token answers every
// code as unknown instead of an empty success.
func TestTokenBinderRejectsTransactions(t *testing.T) {
	token := binder.NewTokenBinder(tokenDescriptor)
	_, err := token.Receiver.OnTransaction(context.Background(), binder.FirstCallTransaction, parcel.New())
	require.ErrorIs(t, err, binder.ErrUnknownTransaction)
}
