package media

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/tools/pkg/testutil"
	"github.com/stretchr/testify/require"
)

// routeFixtureBinder records a generated request and supplies a fixed reply.
//
// Example: exercise AudioService without a Binder device.
type routeFixtureBinder struct {
	*testutil.MockBinder
	namespace routeFixtureNamespace
	request   []byte
	objects   []uint64
	reply     []byte
}

// routeFixtureNamespace is the Binder namespace owning the fixture's handles.
//
// Example: serialize callback handle 42 to the fixture remote.
type routeFixtureNamespace struct {
	binder.VersionAwareTransport
}

// Transport returns the namespace shared by the remote and its callbacks.
//
// Example: construct a callback proxy that the remote may receive.
func (b *routeFixtureBinder) Transport() binder.VersionAwareTransport { return &b.namespace }

// Transact captures bytes before the generated proxy recycles its request.
//
// Example: inspect a callback handle and return a source-derived route.
func (b *routeFixtureBinder) Transact(
	_ context.Context,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	p *parcel.Parcel,
) (*parcel.Parcel, error) {
	b.request = append([]byte(nil), p.Data()...)
	b.objects = append([]uint64(nil), p.Objects()...)
	return parcel.FromBytes(b.reply), nil
}

// TestGeneratedRouteWireFixtures checks callback and nullable reply contracts.
//
// Example: distinguish an absent Bluetooth name from an empty name.
func TestGeneratedRouteWireFixtures(t *testing.T) {
	t.Parallel()

	// Source-derived Java Binder, 64-bit object layout, modern system header;
	// callback handle 42 at offset 72. Not a capture from a device.
	// IAudioService.aidl declares startWatchingRoutes(observer), AudioRoutesInfo
	// writes TextUtils CharSequence then mainType, and TextUtils uses kind 1
	// followed by a nullable string:
	// https://android.googlesource.com/platform/frameworks/base/+/android-10.0.0_r1/media/java/android/media/IAudioService.aidl
	// https://android.googlesource.com/platform/frameworks/base/+/android-10.0.0_r1/media/java/android/media/AudioRoutesInfo.java
	// https://android.googlesource.com/platform/frameworks/base/+/android-10.0.0_r1/core/java/android/text/TextUtils.java
	// https://android.googlesource.com/platform/frameworks/native/+/android-14.0.0_r1/libs/binder/Parcel.cpp
	request, err := hex.DecodeString("00000080ffffffff545359531b00000061006e00640072006f00690064002e006d0065006400690061002e00490041007500640069006f0053006500720076006900630065000000852a6873130000002a0000000000000000000000000000000c000000")
	require.NoError(t, err)
	name := "A"
	for _, tc := range []struct {
		name   string
		reply  []byte
		want   *string
		failed bool
	}{
		{name: "null", reply: []byte{0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 255, 255, 255, 255, 8, 0, 0, 0}},
		{name: "empty", reply: []byte{0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 8, 0, 0, 0}, want: new(string)},
		{name: "nonempty", reply: []byte{0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 'A', 0, 0, 0, 8, 0, 0, 0}, want: &name},
		{name: "truncated", reply: []byte{0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0}, failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote := &routeFixtureBinder{MockBinder: testutil.NewMockBinder(), reply: tc.reply}
			observer := NewAudioRoutesObserverProxy(binder.NewProxyBinder(remote.Transport(), binder.CallerIdentity{}, 42))
			got, err := NewAudioServiceProxy(remote).StartWatchingRoutes(context.Background(), observer)
			if tc.failed {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.want, got.BluetoothName)
				require.EqualValues(t, 8, got.MainType)
			}
			require.Equal(t, request, remote.request)
			require.Equal(t, []uint64{72}, remote.objects)
		})
	}
}

// routeCaptureTransport records the translated request sent to a Binder driver.
//
// Example: compare callback offsets across Android API levels.
type routeCaptureTransport struct {
	binder.Transport
	request []byte
	objects []uint64
}

// Transact returns a fixed null-name route after capturing the request.
//
// Example: exercise the version-aware adapter without a device.
func (b *routeCaptureTransport) Transact(
	_ context.Context,
	_ uint32,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	p *parcel.Parcel,
) (*parcel.Parcel, error) {
	b.request = append([]byte(nil), p.Data()...)
	b.objects = append([]uint64(nil), p.Objects()...)
	return parcel.FromBytes([]byte{0, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 255, 255, 255, 255, 8, 0, 0, 0}), nil
}

// RegisterReceiver assigns a local callback cookie in the fixture transport.
//
// Example: serialize an initially unregistered local Binder.
func (*routeCaptureTransport) RegisterReceiver(context.Context, binder.TransactionReceiver) uintptr {
	return 42
}

// UnregisterReceiver releases a fixture callback registration.
//
// Example: clean up after the generated transaction completes.
func (*routeCaptureTransport) UnregisterReceiver(context.Context, uintptr) error {
	return nil
}

// TestGeneratedRouteObjectOffsets checks the version-aware consumer path.
//
// Example: the API 29 token is four bytes shorter than the API 34 token.
func TestGeneratedRouteObjectOffsets(t *testing.T) {
	// The interface token and 64-bit object offsets are source-derived, not
	// captured: Android 10 has no vendor header; Android 14 adds SYST.
	// https://android.googlesource.com/platform/frameworks/native/+/android-10.0.0_r1/libs/binder/Parcel.cpp
	// https://android.googlesource.com/platform/frameworks/native/+/android-14.0.0_r1/libs/binder/Parcel.cpp
	oldRevisions, oldTables := versionaware.Revisions, versionaware.Tables
	versionaware.Revisions = versionaware.APIRevisions{29: {"29.fixture"}, 34: {"34.fixture"}}
	versionaware.Tables = versionaware.MultiVersionTable{
		"29.fixture": {{Descriptor: DescriptorIAudioService, Methods: []versionaware.MethodEntry{{Method: MethodIAudioServiceStartWatchingRoutes, Code: 1}}}},
		"34.fixture": {{Descriptor: DescriptorIAudioService, Methods: []versionaware.MethodEntry{{Method: MethodIAudioServiceStartWatchingRoutes, Code: 1}}}},
	}
	t.Cleanup(func() { versionaware.Revisions, versionaware.Tables = oldRevisions, oldTables })
	for _, tc := range []struct {
		api    int
		offset uint64
	}{{29, 68}, {34, 72}} {
		capture := &routeCaptureTransport{}
		transport, err := versionaware.NewTransport(context.Background(), capture, tc.api, versionaware.OptionCachePath(""))
		require.NoError(t, err)
		transport.MergeTable(versionaware.VersionTable{DescriptorIAudioService: {MethodIAudioServiceStartWatchingRoutes: 1}})
		proxy := NewAudioServiceProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
		observer := NewAudioRoutesObserverProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 42))
		result, err := proxy.StartWatchingRoutes(context.Background(), observer)
		require.NoError(t, err)
		require.Nil(t, result.BluetoothName)
		require.EqualValues(t, 8, result.MainType)
		require.Equal(t, []uint64{tc.offset}, capture.objects)
		require.Equal(t, []byte{0x85, 0x2a, 0x68, 0x73}, capture.request[tc.offset:tc.offset+4])
	}
}

// TestGeneratedBluetoothScoWire checks versioned Binder and following arguments.
//
// Example: Android 10 must read SDK 29 immediately after its Binder object.
func TestGeneratedBluetoothScoWire(t *testing.T) {
	// Source-derived 64-bit Java Binder requests, not a capture:
	// https://android.googlesource.com/platform/frameworks/base/+/android-10.0.0_r1/media/java/android/media/IAudioService.aidl
	// https://android.googlesource.com/platform/frameworks/native/+/android-10.0.0_r1/libs/binder/Parcel.cpp
	// https://android.googlesource.com/platform/frameworks/native/+/android-14.0.0_r35/libs/binder/Parcel.cpp
	descriptor, err := hex.DecodeString("1b00000061006e00640072006f00690064002e006d0065006400690061002e00490041007500640069006f0053006500720076006900630065000000")
	require.NoError(t, err)
	oldRevisions, oldTables := versionaware.Revisions, versionaware.Tables
	versionaware.Revisions = versionaware.APIRevisions{29: {"29.sco"}, 34: {"34.sco"}}
	versionaware.Tables = versionaware.MultiVersionTable{
		"29.sco": {{Descriptor: DescriptorIAudioService, Methods: []versionaware.MethodEntry{{Method: MethodIAudioServiceStartBluetoothSco, Code: 1}}}},
		"34.sco": {{Descriptor: DescriptorIAudioService, Methods: []versionaware.MethodEntry{{Method: MethodIAudioServiceStartBluetoothSco, Code: 1}}}},
	}
	t.Cleanup(func() { versionaware.Revisions, versionaware.Tables = oldRevisions, oldTables })
	for _, api := range []int{29, 34} {
		for _, kind := range []string{"null", "remote", "local"} {
			capture := &routeCaptureTransport{}
			transport, err := versionaware.NewTransport(context.Background(), capture, api, versionaware.OptionCachePath(""))
			require.NoError(t, err)
			transport.MergeTable(versionaware.VersionTable{DescriptorIAudioService: {MethodIAudioServiceStartBluetoothSco: 1}})
			proxy := NewAudioServiceProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
			var callback binder.IBinder
			var local *binder.StubBinder
			switch kind {
			case "remote":
				callback = binder.NewProxyBinder(transport, binder.CallerIdentity{}, 42)
			case "local":
				local = binder.NewStubBinder(nil)
				callback = local
			}
			require.NoError(t, proxy.StartBluetoothSco(context.Background(), callback, 29))
			expected := []byte{0, 0, 0, 0x80, 0xff, 0xff, 0xff, 0xff}
			if api != 29 {
				expected = append(expected, 0x54, 0x53, 0x59, 0x53)
			}
			expected = append(expected, descriptor...)
			offset := uint64(len(expected))
			object := []byte{0x85, 0x2a, 0x62, 0x73, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
			if api == 29 {
				object[4], object[5] = 0x13, 1
			}
			switch kind {
			case "remote":
				object[2], object[4], object[8] = 0x68, 0x13, 42
			case "local":
				object[4], object[5] = 0x13, 1
				binary.LittleEndian.PutUint64(object[8:16], uint64(local.BinderPtr()))
				binary.LittleEndian.PutUint64(object[16:24], 42)
			}
			expected = append(expected, object...)
			if api != 29 {
				if kind != "null" {
					expected = append(expected, 12, 0, 0, 0)
				} else {
					expected = append(expected, 0, 0, 0, 0)
				}
			}
			expected = append(expected, 29, 0, 0, 0)
			require.Equal(t, expected, capture.request, "API %d kind %s", api, kind)
			if kind != "null" {
				require.Equal(t, []uint64{offset}, capture.objects)
			} else {
				require.Empty(t, capture.objects)
			}
			if local != nil {
				require.NoError(t, local.Release(context.Background()))
			}
		}
	}
}
