package parcel

import (
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/require"
)

// appearanceFixtureWords appends little-endian Android parcel words.
//
// Example: encode the presence and array lengths of a ColorStateList.
func appearanceFixtureWords(data []byte, words ...int32) []byte {
	for _, word := range words {
		data = binary.LittleEndian.AppendUint32(data, uint32(word))
	}
	return data
}

// appearanceFixtureString16 appends a fixture string with Android UTF-16 alignment.
//
// Example: encode the LocaleList parcelable class name.
func appearanceFixtureString16(data []byte, text string) []byte {
	data = appearanceFixtureWords(data, int32(len(text)))
	for _, b := range []byte(text) {
		data = append(data, b, 0)
	}
	data = append(data, 0, 0)
	for len(data)%4 != 0 {
		data = append(data, 0)
	}
	return data
}

// appearanceFixture builds a source-derived TextAppearanceSpan with optional nested values.
//
// Example: exercise non-null ColorStateLists and LocaleList on Android 14.
func appearanceFixture(api int, nested bool) []byte {
	// Source-derived fixtures, not device captures. TextUtils writes kind, text,
	// span ID, payload, three location words and a zero terminator. TextAppearanceSpan
	// and ColorStateList define the variable payload for both releases:
	// https://raw.githubusercontent.com/aosp-mirror/platform_frameworks_base/android-10.0.0_r1/core/java/android/text/style/TextAppearanceSpan.java
	// https://raw.githubusercontent.com/aosp-mirror/platform_frameworks_base/android-14.0.0_r35/core/java/android/text/style/TextAppearanceSpan.java
	// https://raw.githubusercontent.com/aosp-mirror/platform_frameworks_base/android-14.0.0_r35/core/java/android/content/res/ColorStateList.java
	data := appearanceFixtureWords(nil, 0)
	if api == 29 {
		data = append(data, 1, 0, 0, 0, 0xe9, 0, 0, 0)
	} else {
		data = append(data, 2, 0, 0, 0, 0xc3, 0xa9, 0, 0)
	}
	data = appearanceFixtureWords(data, 17, -1, 1, 12)
	if nested {
		// Two lists with distinct, variable-length state arrays and colors.
		data = appearanceFixtureWords(data, 1, 2, 2, 11, -12, 0, 2, 101, 102)
		data = appearanceFixtureWords(data, 1, 1, 1, 21, 1, 201)
	} else {
		data = appearanceFixtureWords(data, 0, 0)
	}
	data = appearanceFixtureWords(data, 33, 44, 400)
	if nested {
		data = appearanceFixtureString16(data, "android.os.LocaleList")
		if api == 29 {
			data = append(data, 2, 0, 0, 0, 'e', 0, 'n', 0, 0, 0, 0, 0)
		} else {
			data = append(data, 2, 0, 0, 0, 'e', 'n', 0, 0)
		}
	} else {
		data = appearanceFixtureWords(data, -1)
	}
	data = appearanceFixtureWords(data, 1, 2, 3, 4, 1, 0, 1, 5, -1, -1)
	return appearanceFixtureWords(data, 0, 1, 33, 0)
}

// TestTextAppearanceSpanNestedFixture checks nested payloads and list boundaries.
//
// Example: skip a styled list item without consuming the following item.
func TestTextAppearanceSpanNestedFixture(t *testing.T) {
	t.Parallel()
	for _, api := range []int{29, 34} {
		for _, nested := range []bool{false, true} {
			fixture := appearanceFixture(api, nested)
			for _, mode := range []int{0, 1, 2} {
				wire := append([]byte(nil), fixture...)
				if mode == 2 {
					wire = append(appearanceFixtureWords(nil, 2, 10), fixture...)
					wire = appearanceFixtureWords(wire, 1, 0x12345678)
				} else {
					wire = appearanceFixtureWords(wire, 0x12345678)
				}
				p := FromBytes(wire)
				p.SetTargetAPILevel(api)
				switch mode {
				case 0:
					text, err := ReadPlainCharSequence(p)
					require.NoError(t, err, "API %d nested %t", api, nested)
					require.NotNil(t, text)
					require.Equal(t, "é", *text)
				case 1:
					require.NoError(t, SkipCharSequence(p), "API %d nested %t", api, nested)
				case 2:
					require.NoError(t, p.SkipWriteList(), "API %d nested %t", api, nested)
					require.Equal(t, len(wire), p.Position())
					continue
				}
				next, err := p.ReadInt32()
				require.NoError(t, err)
				require.EqualValues(t, 0x12345678, next)
			}
			for n := range len(fixture) {
				p := FromBytes(fixture[:n])
				p.SetTargetAPILevel(api)
				_, err := ReadPlainCharSequence(p)
				require.Error(t, err, "API %d nested %t truncated at %d", api, nested, n)
			}
		}
	}
}

// TestTextAppearanceSpanMalformedNested rejects malformed nested structures.
//
// Example: reject an invalid ColorStateList count instead of skipping a field.
func TestTextAppearanceSpanMalformedNested(t *testing.T) {
	t.Parallel()
	for _, api := range []int{29, 34} {
		for _, count := range []int32{-2, 0x7fffffff} {
			wire := appearanceFixtureWords(nil, 0, 0, 0, 17, -1, 1, 12, 1, count)
			p := FromBytes(wire)
			p.SetTargetAPILevel(api)
			_, err := ReadPlainCharSequence(p)
			require.Error(t, err, "API %d state count %d", api, count)
			wire = appearanceFixtureWords(nil, 0, 0, 0, 17, -1, 1, 12, 1, 1, count)
			p = FromBytes(wire)
			p.SetTargetAPILevel(api)
			_, err = ReadPlainCharSequence(p)
			require.Error(t, err, "API %d array count %d", api, count)
		}
		wire := appearanceFixtureWords(nil, 0, 0, 0, 17, -1, 1, 12, 0, 0, 33, 44, 400)
		wire = appearanceFixtureString16(wire, "wrong.Class")
		if api == 29 {
			wire = append(wire, 2, 0, 0, 0, 'e', 0, 'n', 0, 0, 0, 0, 0)
		} else {
			wire = append(wire, 2, 0, 0, 0, 'e', 'n', 0, 0)
		}
		wire = appearanceFixtureWords(wire, 1, 2, 3, 4, 1, 0, 1, 5, -1, -1, 0, 1, 33, 0, 123)
		p := FromBytes(wire)
		p.SetTargetAPILevel(api)
		_, err := ReadPlainCharSequence(p)
		require.Error(t, err, "API %d wrong locale class", api)
	}
}
