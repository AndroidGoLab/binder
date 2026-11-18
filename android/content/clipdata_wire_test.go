package content

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/parcel"
)

// TestClipDataLegacyItemProjection preserves the readable prefix of a Java clip.
//
// Example: a present StringUri prevents interpreting its payload as a second item.
func TestClipDataLegacyItemProjection(t *testing.T) {
	t.Parallel()
	first, second := "first", "second"
	var expected parcel.Parcel
	writeClipHeader(&expected)
	writeClipTextItem(&expected, first)
	writeClipTextItem(&expected, second)
	var allNull ClipData
	expected.SetPosition(0)
	require.NoError(t, allNull.UnmarshalParcel(&expected))
	require.Len(t, allNull.Items, 2)
	require.Equal(t, &first, allNull.Items[0].Text)
	require.Equal(t, &second, allNull.Items[1].Text)
	require.Equal(t, expected.Len(), expected.Position())
	var encoded parcel.Parcel
	require.NoError(t, allNull.MarshalParcel(context.Background(), &encoded))
	require.Equal(t, expected.Data(), encoded.Data())

	var image parcel.Parcel
	writeClipHeader(&image)
	parcel.WritePlainCharSequence(&image, &first)
	image.WriteNullableString(nil)
	image.WriteInt32(0)
	image.WriteInt32(0)
	image.WriteInt32(1)
	stop := image.Len()
	image.WriteInt32(1) // StringUri kind
	image.WriteString("content://test/image")
	image.WriteInt32(0)
	image.WriteInt32(0)
	writeClipTextItem(&image, second)
	image.SetPosition(0)
	var partial ClipData
	require.NoError(t, partial.UnmarshalParcel(&image))
	require.Len(t, partial.Items, 2)
	require.Equal(t, &first, partial.Items[0].Text)
	require.Nil(t, partial.Items[1].Text)
	require.Equal(t, stop, image.Position())
}

// writeClipHeader writes an empty description and the count for a two-item clip.
//
// Example: text clips need no icon or Bundle payloads.
func writeClipHeader(p *parcel.Parcel) {
	parcel.WritePlainCharSequence(p, nil)
	p.WriteStringList(nil)
	p.WriteInt32(-1)
	p.WriteInt64(0)
	p.WriteBool(false)
	p.WriteInt32(0)
	p.WriteInt32(-1)
	p.WriteInt32(0)
	p.WriteInt32(2)
}

// writeClipTextItem writes text followed by the five absent typed item members.
//
// Example: a plain string item has no Intent, Uri, activity or classification.
func writeClipTextItem(
	p *parcel.Parcel,
	text string,
) {
	parcel.WritePlainCharSequence(p, &text)
	p.WriteNullableString(nil)
	for range 5 {
		p.WriteInt32(0)
	}
}
