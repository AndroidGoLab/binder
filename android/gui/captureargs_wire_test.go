package gui

import (
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestCaptureArgsEmptyHandlesClearPreviousValue checks reuse of a native result.
//
// Example: an empty exclusion set must not retain an earlier Binder.
func TestCaptureArgsEmptyHandlesClearPreviousValue(t *testing.T) {
	t.Parallel()
	// Source-derived flat CaptureArgs payload: twelve zero-valued scalar
	// words, a zero handle count and a false following hint. No device capture.
	// https://android.googlesource.com/platform/frameworks/native/+/android-14.0.0_r35/libs/gui/LayerState.cpp
	for _, api := range []int{29, 34} {
		value := CaptureArgs{}
		nonempty := make([]byte, 12*4)
		nonempty = append(nonempty, 1, 0, 0, 0)
		object := []byte{0x85, 0x2a, 0x68, 0x73, 0x13, 0, 0, 0, 42, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
		if api == 29 {
			object[5] = 1
		} else {
			object = append(object, 12, 0, 0, 0)
		}
		nonempty = append(nonempty, object...)
		nonempty = append(nonempty, 0, 0, 0, 0)
		first := parcel.FromBytesWithObjects(nonempty, []uint64{52})
		first.SetTargetAPILevel(api)
		require.NoError(t, value.UnmarshalParcel(first))
		require.Len(t, value.ExcludeHandles, 1)
		require.NotNil(t, value.ExcludeHandles[0])
		p := parcel.FromBytes(make([]byte, 14*4))
		p.SetTargetAPILevel(api)
		require.NoError(t, value.UnmarshalParcel(p))
		require.Empty(t, value.ExcludeHandles)
		require.False(t, value.HintForSeamlessTransition)
		require.Equal(t, 14*4, p.Position())
	}
}

func captureWireWords(words ...uint32) []byte {
	data := make([]byte, len(words)*4)
	for i, word := range words {
		binary.LittleEndian.PutUint32(data[i*4:], word)
	}
	return data
}

func TestStructuredCaptureArgsWire(t *testing.T) {
	t.Parallel()

	// AOSP android-16.0.0_r1 CaptureArgs.aidl and ARect.aidl: sized
	// outer parcelable, non-null sized nested Rect, then remaining fields.
	want := captureWireWords(68, 1, 1, 20, 10, 20, 30, 40,
		0x3f000000, 0x3e800000, 1, 0xffffffff, 4, 0, 1, 0, 1)
	args := CaptureArgs{
		PixelFormat: 1, SourceCrop: ARect{Left: 10, Top: 20, Right: 30, Bottom: 40},
		FrameScaleX: 0.5, FrameScaleY: 0.25, CaptureSecureLayers: true,
		Uid: -1, Dataspace: 4, Grayscale: true, HintForSeamlessTransition: true,
	}
	request := parcel.New()
	require.NoError(t, args.marshalCaptureByID(t.Context(), request, binder.SurfaceComposerCaptureStructured))
	require.Equal(t, want, request.Data())

	legacy := parcel.New()
	require.NoError(t, args.MarshalParcel(t.Context(), legacy))
	require.Equal(t, captureWireWords(1, 10, 20, 30, 40,
		0x3f000000, 0x3e800000, 1, 0xffffffff, 4, 0, 1, 0, 1), legacy.Data())
}

func TestCaptureResultBlurFlagWire(t *testing.T) {
	t.Parallel()

	// Samsung b8s API 37 libgui writes capturedBlurLayers between
	// capturedHdrLayers and capturedDataspace.
	data := captureWireWords(0, 0, 0, 0, 1, 1, 0x08810000, 0, 0x3fc00000)
	withBlur := parcel.FromBytes(data)
	var decoded ScreenCaptureResults
	require.NoError(t, decoded.unmarshalCaptureByID(withBlur, binder.SurfaceComposerCaptureStructuredWithBlur))
	require.False(t, decoded.CapturedSecureLayers)
	require.True(t, decoded.CapturedHdrLayers)
	require.True(t, decoded.CapturedBlurLayers)
	require.EqualValues(t, 0x08810000, decoded.CapturedDataspace)
	require.EqualValues(t, 1.5, decoded.HdrSdrRatio)
	require.Nil(t, decoded.GainMap)

	withoutBlur := parcel.FromBytes(data)
	require.Error(t, decoded.unmarshalCaptureByID(withoutBlur, binder.SurfaceComposerCaptureStructured))
}
