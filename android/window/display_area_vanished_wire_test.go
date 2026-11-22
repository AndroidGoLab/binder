package window

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/content/res"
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

// TestDisplayAreaVanishedConfigurationWire checks the complete nested wire body.
//
// Example: AppBounds can be present or null without moving the three outer IDs.
func TestDisplayAreaVanishedConfigurationWire(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	for _, present := range []bool{false, true} {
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
		data.WriteInt32(0)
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
