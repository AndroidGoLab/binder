package camera

import (
	"context"
	"encoding/binary"
	"testing"

	fwkDevice "github.com/AndroidGoLab/binder/android/frameworks/cameraservice/device"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/tools/pkg/testutil"
	"github.com/stretchr/testify/require"
)

// cameraWireBinder records a camera request from an endpoint with an API profile.
//
// Example: inspect the producer and null SurfaceControl references.
type cameraWireBinder struct {
	*testutil.MockBinder
	api int
	data []byte
	objects []uint64
}

// ProtocolCapabilities returns the endpoint's authoritative target profile.
//
// Example: select Android 10 without relying on the host.
func (b *cameraWireBinder) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{APILevel: b.api}
}

// Transact records the raw request and supplies a successful stream identifier.
//
// Example: inspect CreateStreamWithSurface without a device.
func (b *cameraWireBinder) Transact(_ context.Context, _ binder.TransactionCode, _ binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
	b.data = append([]byte(nil), p.Data()...)
	b.objects = append([]uint64(nil), p.Objects()...)
	return parcel.FromBytes([]byte{0, 0, 0, 0, 7, 0, 0, 0}), nil
}

// cameraWireUser exposes the recording Binder through the generated interface.
//
// Example: exercise a raw camera transaction through its consumer.
type cameraWireUser struct {
	fwkDevice.ICameraDeviceUser
	remote binder.IBinder
}

// AsBinder returns the endpoint receiving the camera request.
//
// Example: expose an API 29 recording Binder.
func (u cameraWireUser) AsBinder() binder.IBinder { return u.remote }

// TestCreateStreamBinderWireProfiles checks local and null object boundaries.
//
// Example: keep the field after a 64-bit Android 10 Binder object aligned.
func TestCreateStreamBinderWireProfiles(t *testing.T) {
	t.Parallel()
	// Surface uses a strong producer Binder and a null SurfaceControl Binder;
	// Android 10 and 14 differ in the post-object stability word. The following
	// fixture is source-derived, not a device capture:
	// https://android.googlesource.com/platform/frameworks/native/+/android-10.0.0_r1/libs/binder/Parcel.cpp
	// https://android.googlesource.com/platform/frameworks/native/+/android-14.0.0_r35/libs/binder/Parcel.cpp
	for _, api := range []int{29, 34} {
		remote := &cameraWireBinder{MockBinder: testutil.NewMockBinder(), api: api}
		transport := &registrationTestTransport{}
		producer := binder.NewStubBinder(nil)
		id, err := CreateStreamWithSurface(context.Background(), cameraWireUser{remote: remote}, transport, producer, 640, 480)
		require.NoError(t, err)
		require.EqualValues(t, 7, id)
		require.Len(t, remote.objects, 1)
		offset := int(remote.objects[0])
		size := 24
		if api != 29 { size += 4 }
		require.GreaterOrEqual(t, len(remote.data), offset+2*size)
		require.EqualValues(t, 0x73622a85, binary.LittleEndian.Uint32(remote.data[offset:]))
		require.EqualValues(t, producer.BinderPtr(), binary.LittleEndian.Uint64(remote.data[offset+8:]))
		require.EqualValues(t, producer.Cookie(), binary.LittleEndian.Uint64(remote.data[offset+16:]))
		require.EqualValues(t, 0x73622a85, binary.LittleEndian.Uint32(remote.data[offset+size:]))
		require.Zero(t, binary.LittleEndian.Uint64(remote.data[offset+size+8:]))
		require.Len(t, remote.data, offset+2*size)
		p := parcel.FromBytes(append(append([]byte(nil), remote.data...), 0x78, 0x56, 0x34, 0x12))
		_, err = p.ReadInterfaceToken()
		require.NoError(t, err)
		_, err = p.ReadInt32()
		require.NoError(t, err)
		header := p.Position()
		length, err := p.ReadInt32()
		require.NoError(t, err)
		require.Equal(t, len(remote.data), header+int(length))
		p.SetPosition(header + int(length))
		next, err := p.ReadInt32()
		require.NoError(t, err)
		require.EqualValues(t, 0x12345678, next)
		require.NoError(t, producer.Release(context.Background()))
	}
}
