package parcel

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"
)

// spanWords appends Android little-endian int32 fields to a wire fixture.
//
// Example: encode a span's start, end and flags.
func spanWords(data []byte, values ...int32) []byte {
	for _, value := range values {
		data = binary.LittleEndian.AppendUint32(data, uint32(value))
	}
	return data
}

// TestCharSequenceWireProfiles exercises source-derived TextUtils parcels.
//
// Example: preserve the next field after a styled non-ASCII name.
func TestCharSequenceWireProfiles(t *testing.T) {
	t.Parallel()
	// Android 10 TextUtils uses String16; Android 14 uses String8. The fixed
	// one-character fixture is U+00E9; 0x12345678 is the next field, not a
	// span. Source-derived, not a device capture:
	// https://android.googlesource.com/platform/frameworks/base/+/android-10.0.0_r1/core/java/android/text/TextUtils.java
	// https://android.googlesource.com/platform/frameworks/base/+/android-14.0.0_r35/core/java/android/text/TextUtils.java
	for _, tc := range []struct {
		api  int
		text []byte
	}{
		{29, []byte{1, 0, 0, 0, 0xe9, 0, 0, 0}},
		{34, []byte{2, 0, 0, 0, 0xc3, 0xa9, 0, 0}},
		{0, []byte{2, 0, 0, 0, 0xc3, 0xa9, 0, 0}},
	} {
		value := "é"
		written := New()
		written.SetTargetAPILevel(tc.api)
		WritePlainCharSequence(written, &value)
		require.Equal(t, append(spanWords(nil, 1), tc.text...), written.Data())
		for _, kind := range []int32{0, 1} {
			wire := spanWords(nil, kind)
			wire = append(wire, tc.text...)
			if kind == 0 {
				wire = spanWords(wire, 2, 0x11223344, 0, 1, 33, 0)
			}
			wire = spanWords(wire, 0x12345678)
			for _, skip := range []bool{false, true} {
				p := FromBytes(wire)
				p.SetTargetAPILevel(tc.api)
				if skip {
					require.NoError(t, SkipCharSequence(p))
				} else {
					value, err := ReadPlainCharSequence(p)
					require.NoError(t, err)
					require.NotNil(t, value)
					require.Equal(t, "é", *value)
				}
				next, err := p.ReadInt32()
				require.NoError(t, err)
				require.EqualValues(t, 0x12345678, next)
			}
		}
	}
}

// TestCharSequenceNullAndMalformed validates null boundaries and malformed spans.
//
// Example: reject truncated span payloads instead of consuming another field.
func TestCharSequenceNullAndMalformed(t *testing.T) {
	t.Parallel()
	for _, api := range []int{29, 34} {
		written := New()
		written.SetTargetAPILevel(api)
		WritePlainCharSequence(written, nil)
		require.Equal(t, spanWords(nil, 1, -1), written.Data())
		for _, kind := range []int32{0, 1} {
			for _, skip := range []bool{false, true} {
				p := FromBytes(spanWords(nil, kind, -1, 123))
				p.SetTargetAPILevel(api)
				if skip {
					require.NoError(t, SkipCharSequence(p))
				} else {
					value, err := ReadPlainCharSequence(p)
					require.NoError(t, err)
					require.Nil(t, value)
				}
				next, err := p.ReadInt32()
				require.NoError(t, err)
				require.EqualValues(t, 123, next)
				p = FromBytes(spanWords(nil, kind, -1, 123))
				p.SetTargetAPILevel(api)
				require.NoError(t, p.SkipWriteValue(ValCharSequence))
				next, err = p.ReadInt32()
				require.NoError(t, err)
				require.EqualValues(t, 123, next)
			}
		}
		// A foreground-color span without its payload or where triple.
		p := FromBytes([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0})
		p.SetTargetAPILevel(api)
		_, err := ReadPlainCharSequence(p)
		require.Error(t, err)
	}
}

// spanString16 appends a source-derived Android UTF-16 string field.
//
// Example: encode a LocaleList parcelable class name.
func spanString16(data []byte, text string) []byte {
	units := utf16.Encode([]rune(text))
	data = spanWords(data, int32(len(units)))
	for _, unit := range units {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	data = append(data, 0, 0)
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	return data
}

// TestCharSequenceSupportedSpans checks each supported payload and list skip.
//
// Example: skip a ColorStateList nested in TextAppearance without losing data.
func TestCharSequenceSupportedSpans(t *testing.T) {
	t.Parallel()
	// Schemas are from TextUtils and each ParcelableSpan writer in these tags:
	// https://android.googlesource.com/platform/frameworks/base/+/android-10.0.0_r1/core/java/android/text/style/
	// https://android.googlesource.com/platform/frameworks/base/+/android-14.0.0_r35/core/java/android/text/style/
	for _, api := range []int{29, 34} {
		locale := []byte{2, 0, 0, 0, 'e', 0, 'n', 0, 0, 0, 0, 0}
		if api == 34 {
			locale = []byte{2, 0, 0, 0, 'e', 'n', 0, 0}
		}
		appearance := spanWords(nil, -1, 1, 12)
		// Two non-null color lists, each with one state array and one color.
		appearance = spanWords(appearance, 1, 1, 2, 1, -2, 1, 42, 1, 1, -1, 1, 17)
		appearance = spanWords(appearance, 100, 200, 400)
		appearance = spanString16(appearance, "android.os.LocaleList")
		appearance = append(appearance, locale...)
		appearance = spanWords(appearance, 1, 2, 3, 4, 5, 6, 7, 8, -1, -1)
		nullAppearance := spanWords(nil, -1, 1, 12, 0, 0, 100, 200, 400, -1, 1, 2, 3, 4, 5, 6, 7, 8, -1, -1)
		style := spanWords(nil, 7)
		if api == 34 {
			style = spanWords(style, 9)
		}
		for _, tc := range []struct {
			id      int32
			payload []byte
		}{
			{1, spanString16(nil, "ALIGN_NORMAL")}, {2, spanWords(nil, 1)},
			{3, spanWords(nil, 1)}, {4, spanWords(nil, 1)}, {5, nil}, {6, nil},
			{7, style}, {8, spanWords(nil, 1, 2, 3, 4)}, {9, spanWords(nil, 1, 2, 3)},
			{10, spanWords(nil, 1, 2)}, {11, spanString16(nil, "url")}, {12, spanWords(nil, 1)},
			{13, spanWords(spanString16(nil, "sans"), 10, 20)}, {14, nil}, {15, nil},
			{16, spanWords(nil, 1, 2)}, {17, appearance}, {17, nullAppearance},
			{18, spanString16(spanString16(nil, "key"), "value")},
			{21, spanWords(nil, 1)}, {23, locale}, {28, spanWords(nil, 1)},
		} {
			wire := spanWords(nil, 0, 0, 0, tc.id)
			wire = append(wire, tc.payload...)
			wire = spanWords(wire, 0, 1, 33, 0, 123)
			for _, mode := range []int{0, 1, 2} {
				p := FromBytes(wire)
				p.SetTargetAPILevel(api)
				switch mode {
				case 0:
					_, err := ReadPlainCharSequence(p)
					require.NoError(t, err, "API %d span %d", api, tc.id)
				case 1:
					require.NoError(t, SkipCharSequence(p), "API %d span %d", api, tc.id)
				case 2:
					require.NoError(t, p.SkipWriteValue(ValCharSequence), "API %d span %d", api, tc.id)
				}
				next, err := p.ReadInt32()
				require.NoError(t, err)
				require.EqualValues(t, 123, next, "API %d span %d", api, tc.id)
			}
			for n := 12; n < len(wire)-4; n++ {
				p := FromBytes(wire[:n])
				p.SetTargetAPILevel(api)
				_, err := ReadPlainCharSequence(p)
				require.Error(t, err, "API %d span %d truncated at %d", api, tc.id, n)
			}
		}
		for _, unsupported := range []int32{19, 20, 22, 24, 25, 26, 27, 29, 30, 99} {
			p := FromBytes(spanWords(nil, 0, 0, 0, unsupported))
			p.SetTargetAPILevel(api)
			_, err := ReadPlainCharSequence(p)
			require.Error(t, err)
		}
	}
}
