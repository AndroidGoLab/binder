package window

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/content/res"
	restypes "github.com/AndroidGoLab/binder/android/content/res/types"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// vanishedRecorder captures only the callback exercised by the wire fixture.
//
// Example: a malformed Configuration never reaches the implementation.
type vanishedRecorder struct {
	IDisplayAreaOrganizer
	got *DisplayAreaInfo
}

// OnDisplayAreaVanished records the decoded callback.
//
// Example: distinct display IDs prove where the Configuration codec ended.
func (r *vanishedRecorder) OnDisplayAreaVanished(_ context.Context, info DisplayAreaInfo) error {
	r.got = &info
	return nil
}

// vanishedTransport delivers generated proxy requests to the generated stub.
//
// Example: a one-way callback consumes precisely the independently assembled wire.
type vanishedTransport struct {
	binder.VersionAwareTransport
	stub    *DisplayAreaOrganizerStub
	request []byte
}

// ResolveCode selects the pinned callback transaction.
//
// Example: OnDisplayAreaVanished is dispatched without a device registry.
func (*vanishedTransport) ResolveCode(
	context.Context,
	string,
	string,
) (binder.TransactionCode, error) {
	return TransactionIDisplayAreaOrganizerOnDisplayAreaVanished, nil
}

// ResolveMethodSignature selects the compiled callback signature.
//
// Example: the typed DisplayAreaInfo keeps its normal envelope.
func (*vanishedTransport) ResolveMethodSignature(
	context.Context,
	string,
	string,
) []string {
	return nil
}

// Transact captures the wire then dispatches it unchanged.
//
// Example: the receiver sees the same bytes that the proxy emitted.
func (r *vanishedTransport) Transact(
	ctx context.Context,
	_ uint32,
	code binder.TransactionCode,
	_ binder.TransactionFlags,
	p *parcel.Parcel,
) (*parcel.Parcel, error) {
	r.request = append(r.request[:0], p.Data()...)
	return r.stub.OnTransaction(ctx, code, p)
}

// TestDisplayAreaVanishedConfigurationWire checks the complete nested wire body.
//
// Example: AppBounds can be present or null without moving the three outer IDs.
func TestDisplayAreaVanishedConfigurationWire(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var reused res.Configuration
	for _, present := range []bool{true, false} {
		data := parcel.New()
		data.WriteInterfaceToken(DescriptorIDisplayAreaOrganizer)
		data.WriteInt32(1)
		require.NoError(t, data.WriteBinderReference(ctx, parcel.BinderReference{}))
		bodyStart := data.Len()
		data.WriteFloat32(1.25)
		data.WriteInt32(310)
		data.WriteInt32(260)
		data.WriteInt32(1)
		data.WriteString("en-US,fr-FR")
		data.WriteBool(present)
		for i := int32(1); i <= 17; i++ {
			data.WriteInt32(i)
		}
		for i := int32(21); i < 25; i++ {
			data.WriteInt32(i)
		}
		if present {
			data.WriteInt32(1)
			for i := int32(25); i < 29; i++ {
				data.WriteInt32(i)
			}
		} else {
			data.WriteInt32(0)
		}
		for i := int32(31); i < 41; i++ {
			data.WriteInt32(i)
		}
		for i := int32(51); i < 55; i++ {
			data.WriteInt32(i)
		}
		bodyEnd := data.Len()
		for i := int32(55); i < 58; i++ {
			data.WriteInt32(i)
		}
		recorder := &vanishedRecorder{}
		stub := DisplayAreaOrganizerStub{Impl: recorder}
		_, err := stub.OnTransaction(ctx, TransactionIDisplayAreaOrganizerOnDisplayAreaVanished, data)
		require.NoError(t, err)
		require.NotNil(t, recorder.got)
		require.Equal(t, int32(51), recorder.got.Configuration.AssetsSeq)
		require.Equal(t, int32(54), recorder.got.Configuration.GrammaticalGender)
		require.Equal(t, int32(55), recorder.got.DisplayId)
		require.Equal(t, int32(56), recorder.got.FeatureId)
		require.Equal(t, int32(57), recorder.got.RootDisplayAreaId)
		require.Equal(t, data.Len(), data.Position())

		body := data.Data()[bodyStart:bodyEnd]
		var canonical res.Configuration
		require.NoError(t, reused.UnmarshalParcel(parcel.FromBytes(body)))
		require.Equal(t, present, reused.UserSetLocale)
		if present {
			require.NotNil(t, reused.WindowConfiguration.AppBounds)
		} else {
			require.Nil(t, reused.WindowConfiguration.AppBounds)
		}
		input := *recorder.got
		recorder.got = nil
		transport := &vanishedTransport{stub: &stub}
		proxy := NewDisplayAreaOrganizerProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
		require.NoError(t, proxy.OnDisplayAreaVanished(ctx, input))
		require.Equal(t, data.Data(), transport.request)
		require.NotNil(t, recorder.got)
		require.Equal(t, int32(57), recorder.got.RootDisplayAreaId)

		require.NoError(t, canonical.UnmarshalParcel(parcel.FromBytes(body)))
		encoded := parcel.New()
		require.NoError(t, canonical.MarshalParcel(ctx, encoded))
		require.Equal(t, body, encoded.Data())
		encoded = parcel.New()
		require.NoError(t, recorder.got.Configuration.MarshalParcel(ctx, encoded))
		require.Equal(t, body, encoded.Data())

		recorder.got = nil
		truncated := parcel.FromBytesWithObjects(data.Data()[:bodyEnd-1], data.Objects())
		_, err = stub.OnTransaction(ctx, TransactionIDisplayAreaOrganizerOnDisplayAreaVanished, truncated)
		require.Error(t, err)
		require.Nil(t, recorder.got)
	}
}

// TestConfigurationRequiresLocaleList checks the mandatory typed member.
//
// Example: a nil Go field emits an empty locale list, not a null Java object.
func TestConfigurationRequiresLocaleList(t *testing.T) {
	t.Parallel()
	p := parcel.New()
	defer
	// Release the test-owned parcel without hiding an earlier failure.
	//
	// Example: still report close failure after a failed wire assertion.
	func() {
		if err := p.Recycle(); err != nil {
			t.Errorf("recycling configuration parcel: %v", err)
		}
	}()
	var cfg res.Configuration
	require.NoError(t, cfg.MarshalParcel(t.Context(), p))
	split := parcel.New()
	defer
	// Release the test-owned parcel without hiding an earlier failure.
	//
	// Example: still report close failure after a failed wire assertion.
	func() {
		if err := split.Recycle(); err != nil {
			t.Errorf("recycling split configuration parcel: %v", err)
		}
	}()
	var splitCfg restypes.Configuration
	require.NoError(t, splitCfg.MarshalParcel(t.Context(), split))
	require.Equal(t, p.Data(), split.Data())
	p.SetPosition(12)
	marker, err := p.ReadInt32()
	require.NoError(t, err)
	require.Equal(t, int32(1), marker)
	locale, err := p.ReadString()
	require.NoError(t, err)
	require.Empty(t, locale)
	bad := append([]byte(nil), p.Data()...)
	clear(bad[12:16])
	in := parcel.FromBytes(bad)
	require.ErrorIs(t, cfg.UnmarshalParcel(in), parcel.ErrIncompleteCodec)
	require.Equal(t, 16, in.Position())
	splitIn := parcel.FromBytes(bad)
	require.ErrorIs(t, splitCfg.UnmarshalParcel(splitIn), parcel.ErrIncompleteCodec)
	require.Equal(t, 16, splitIn.Position())
}

func (t *vanishedTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
