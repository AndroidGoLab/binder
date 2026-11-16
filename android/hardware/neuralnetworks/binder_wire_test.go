package neuralnetworks

import (
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestDeviceBufferNullableBinderReuse verifies null clears an existing interface.
//
// Example: decode an absent buffer into a previously populated result.
func TestDeviceBufferNullableBinderReuse(t *testing.T) {
	t.Parallel()
	// Source-derived 64-bit AIDL parcelables, not device captures. DeviceBuffer
	// contains IBuffer then token; the local profile selects the Binder suffix:
	// https://android.googlesource.com/platform/hardware/interfaces/+/android-14.0.0_r35/neuralnetworks/aidl/android/hardware/neuralnetworks/DeviceBuffer.aidl
	// https://android.googlesource.com/platform/frameworks/native/+/android-14.0.0_r35/libs/binder/Parcel.cpp
	for _, api := range []int{29, 34} {
		for _, initiallySet := range []bool{false, true} {
			var got DeviceBuffer
			if initiallySet {
				object := []byte{0x85, 0x2a, 0x68, 0x73, 0x13, 0, 0, 0, 42, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
				if api == 29 { object[5] = 1 } else { object = append(object, 12, 0, 0, 0) }
				data := append([]byte{0, 0, 0, 0}, object...)
				data = append(data, 7, 0, 0, 0)
				binary.LittleEndian.PutUint32(data, uint32(len(data)))
				p := parcel.FromBytesWithObjects(data, []uint64{4})
				p.SetTargetAPILevel(api)
				require.NoError(t, got.UnmarshalParcel(p))
				require.NotNil(t, got.Buffer)
			}
			null := []byte{0x85, 0x2a, 0x62, 0x73, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
			if api == 29 { null[4], null[5] = 0x13, 1 } else { null = append(null, 0, 0, 0, 0) }
			data := append([]byte{0, 0, 0, 0}, null...)
			data = append(data, 8, 0, 0, 0)
			binary.LittleEndian.PutUint32(data, uint32(len(data)))
			p := parcel.FromBytes(data)
			p.SetTargetAPILevel(api)
			require.NoError(t, got.UnmarshalParcel(p))
			require.Nil(t, got.Buffer, "API %d reused %t", api, initiallySet)
			require.EqualValues(t, 8, got.Token)
			require.Equal(t, len(data), p.Position())
		}
	}
}
