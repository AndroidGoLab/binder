package main

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

type clipboardEndpoint struct {
	binder.IBinder
	metadata binder.MethodMetadata
	request  []byte
}

func (e *clipboardEndpoint) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return e.metadata, nil
}
func (*clipboardEndpoint) Identity() binder.CallerIdentity {
	return binder.CallerIdentity{PackageName: "pkg", AttributionTag: "tag", UserID: 7}
}
func (e *clipboardEndpoint) Transact(_ context.Context, _ binder.TransactionCode, _ binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
	e.request = append([]byte(nil), p.Data()...)
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteInt32(0)
	return reply, nil
}

func TestClipboardGetPreflightsAmbiguityAndPreservesWire(t *testing.T) {
	t.Parallel()
	const stringType = "Ljava/lang/String;"
	e := &clipboardEndpoint{metadata: binder.MethodMetadata{Code: 42, Signature: []string{stringType, stringType, "I", "I"}}}
	_, err := getPrimaryClipText(t.Context(), e)
	require.ErrorContains(t, err, "returned null ClipData")
	expected := parcel.New()
	defer expected.Recycle()
	expected.WriteInterfaceToken(content.DescriptorIClipboard)
	expected.WriteString16("pkg")
	expected.WriteString16("tag")
	expected.WriteInt32(7)
	expected.WriteInt32(defaultDeviceID)
	require.Equal(t, expected.Data(), e.request)
	e.request = nil
	e.metadata.Signature = []string{stringType, "I"}
	_, err = getPrimaryClipText(t.Context(), e)
	require.ErrorIs(t, err, binder.ErrSignatureMismatch)
	require.Nil(t, e.request)
}
