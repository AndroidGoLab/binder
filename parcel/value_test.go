package parcel

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func strPtr(s string) *string { return &s }

// sampleValues has one value of every Parcel.writeValue tag, plus the null
// form of each nullable container.
func sampleValues() []Value {
	return []Value{
		NullValue{},
		StringValue("ünï"),
		IntValue(-7),
		ShortValue(-3),
		ByteValue(-2),
		CharValue('Ж'),
		LongValue(-1 << 40),
		FloatValue(1.5),
		DoubleValue(-2.25),
		BoolValue(true),
		BoolValue(false),
		CharSequenceValue{Text: strPtr("plain")},
		CharSequenceValue{},
		SizeValue{Width: 3, Height: 4},
		SizeFValue{Width: 0.5, Height: 2},
		ByteArrayValue{1, 2, 3, 4, 5},
		ByteArrayValue(nil),
		BoolArrayValue{true, false},
		IntArrayValue{1, -1},
		IntArrayValue(nil),
		ShortArrayValue{-5, 5},
		CharArrayValue{'a', 'b'},
		LongArrayValue{1 << 33},
		FloatArrayValue{0.25},
		DoubleArrayValue{0.125},
		StringArrayValue{strPtr("a"), nil},
		StringArrayValue(nil),
		CharSequenceArrayValue{{Text: strPtr("x")}, {}},
		ListValue{StringValue("a"), IntValue(1), ListValue{NullValue{}}},
		ListValue(nil),
		ObjectArrayValue{LongValue(9)},
		MapValue{{Key: NullValue{}, Value: IntValue(1)}, {Key: StringValue("k"), Value: MapValue(nil)}},
		SparseArrayValue{{Key: 7, Value: StringValue("v")}},
		SparseBooleanArrayValue{{Key: 2, Value: true}},
		BundleValue{Bundle: &BaseBundle{Entries: []BundleEntry{{Key: "n", Value: IntValue(3)}}}},
		BundleValue{},
		BundleValue{Bundle: &BaseBundle{}},
		PersistableBundleValue{Bundle: &BaseBundle{Native: true, Entries: []BundleEntry{{Key: "p", Value: BoolValue(true)}}}},
		RawParcelable{Class: "com.example.Unknown", Body: []byte{1, 0, 0, 0, 2, 0, 0, 0}},
		RawParcelableArray{Body: []byte{0, 0, 0, 0}},
		SerializableValue{Class: "java.util.Date", Data: []byte{0xac, 0xed}},
	}
}

// TestValueRoundTrip writes every value, reads it back to an equal Value,
// and re-writes it to identical bytes.
func TestValueRoundTrip(t *testing.T) {
	ctx := t.Context()
	for _, v := range sampleValues() {
		p := New()
		require.NoError(t, p.WriteValue(ctx, v), "%#v", v)
		p.SetPosition(0)
		got, err := p.ReadValue()
		require.NoError(t, err, "%#v", v)
		require.Equal(t, v, got)
		require.Equal(t, p.Len(), p.Position(), "%#v not fully consumed", v)

		again := New()
		require.NoError(t, again.WriteValue(ctx, got))
		require.True(t, bytes.Equal(p.Data(), again.Data()), "%#v re-encodes differently", v)
	}
}

// TestValueStyledCharSequence keeps styled span records verbatim.
func TestValueStyledCharSequence(t *testing.T) {
	ctx := t.Context()
	p := New()
	p.WriteInt32(ValCharSequence)
	p.WriteInt32(0) // styled
	p.WriteNullableString(strPtr("hi"))
	p.WriteInt32(0) // span terminator
	p.SetPosition(0)
	got, err := p.ReadValue()
	require.NoError(t, err)
	require.Equal(t, CharSequenceValue{Text: strPtr("hi"), Spans: []byte{0, 0, 0, 0}}, got)
	again := New()
	require.NoError(t, again.WriteValue(ctx, got))
	require.Equal(t, p.Data(), again.Data())
}

// TestBundleKeyAfterUnknownParcelable decodes the entry that follows an
// unregistered Parcelable instead of losing the rest of the Bundle.
func TestBundleKeyAfterUnknownParcelable(t *testing.T) {
	ctx := t.Context()
	in := &BaseBundle{Entries: []BundleEntry{
		{Key: "obj", Value: RawParcelable{Class: "com.example.Unknown", Body: []byte{9, 9, 9, 9}}},
		{Key: "name", Value: StringValue("after")},
	}}
	p := New()
	require.NoError(t, p.WriteBaseBundle(ctx, in))
	p.SetPosition(0)
	got, err := p.ReadBaseBundle()
	require.NoError(t, err)
	require.Equal(t, in, got)
}

// TestValueLengthPrefixMismatch rejects a length prefix that disagrees with
// the body.
func TestValueLengthPrefixMismatch(t *testing.T) {
	p := New()
	p.WriteInt32(ValList)
	p.WriteInt32(8) // claims 8 bytes; the body below is 4
	p.WriteInt32(0) // empty list
	p.WriteInt32(0)
	p.SetPosition(0)
	_, err := p.ReadValue()
	require.Error(t, err)
}

// TestValueUnknownTag rejects a tag Java never writes.
func TestValueUnknownTag(t *testing.T) {
	p := New()
	p.WriteInt32(99)
	p.SetPosition(0)
	_, err := p.ReadValue()
	require.ErrorContains(t, err, "unknown value type 99")
}

// testPoint is a registered Parcelable used by the class-table tests.
type testPoint struct{ X, Y int32 }

// MarshalParcel writes the two coordinates.
func (pt *testPoint) MarshalParcel(_ context.Context, p *Parcel) error {
	p.WriteInt32(pt.X)
	p.WriteInt32(pt.Y)
	return nil
}

// UnmarshalParcel reads the two coordinates.
func (pt *testPoint) UnmarshalParcel(p *Parcel) (err error) {
	if pt.X, err = p.ReadInt32(); err != nil {
		return err
	}
	pt.Y, err = p.ReadInt32()
	return err
}

// TestRegisteredParcelableClass decodes a registered class into its Go type
// and keeps an unregistered one raw, in the same bundle.
func TestRegisteredParcelableClass(t *testing.T) {
	RegisterParcelableClass[testPoint]("android.graphics.TestPoint")
	ctx := t.Context()
	in := &BaseBundle{Entries: []BundleEntry{
		{Key: "pt", Value: ParcelableValue{Class: "android.graphics.TestPoint", Parcelable: &testPoint{X: 3, Y: -4}}},
		{Key: "raw", Value: RawParcelable{Class: "com.example.Unknown", Body: []byte{1, 2, 3, 4}}},
	}}
	p := New()
	require.NoError(t, p.WriteBaseBundle(ctx, in))
	p.SetPosition(0)
	got, err := p.ReadBaseBundle()
	require.NoError(t, err)
	require.Equal(t, in, got)
}

// TestRegisteredParcelableClassShortBody rejects a registered class whose
// length prefix disagrees with what its codec read.
func TestRegisteredParcelableClassShortBody(t *testing.T) {
	RegisterParcelableClass[testPoint]("android.graphics.TestPoint")
	p := New()
	require.NoError(t, p.WriteValue(t.Context(), RawParcelable{Class: "android.graphics.TestPoint", Body: []byte{1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0}}))
	p.SetPosition(0)
	_, err := p.ReadValue()
	require.Error(t, err)
}
