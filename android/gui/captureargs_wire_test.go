package gui

import (
	"testing"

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
