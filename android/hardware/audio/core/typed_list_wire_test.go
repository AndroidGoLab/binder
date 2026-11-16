package core

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/tools/pkg/testutil"
	"github.com/AndroidGoLab/binder/parcel"
)

// audioRouteReply supplies source-derived structured parcelable bytes.
//
// Example: exercise the generated module proxy without an Android device.
type audioRouteReply struct {
	binder.IBinder
	data []byte
}

// Transact returns the source-derived reply bytes.
//
// Example: decode two adjacent sized AudioRoute objects.
func (b *audioRouteReply) Transact(
	_ context.Context,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	return parcel.FromBytes(b.data), nil
}

// TestAudioRouteTypedListSizedBodies checks the generated consumer's body boundary.
//
// Example: an AIDL parcelable's own size header appears exactly once per element.
func TestAudioRouteTypedListSizedBodies(t *testing.T) {
	t.Parallel()
	// Schema: hardware-interfaces/audio/aidl/android/hardware/audio/core/AudioRoute.aidl.
	// Source-derived, not device-captured: AIDL writes size including itself,
	// followed by sourcePortIds, sinkPortId, and isExclusive.
	data := []byte{
		0, 0, 0, 0, 2, 0, 0, 0,
		1, 0, 0, 0, 20, 0, 0, 0, 1, 0, 0, 0, 7, 0, 0, 0, 8, 0, 0, 0, 1, 0, 0, 0,
		1, 0, 0, 0, 16, 0, 0, 0, 0, 0, 0, 0, 9, 0, 0, 0, 0, 0, 0, 0,
	}
	remote := &audioRouteReply{IBinder: testutil.NewMockBinder(), data: data}
	routes, err := NewModuleProxy(remote).GetAudioRoutes(context.Background())
	if err != nil || len(routes) != 2 || len(routes[0].SourcePortIds) != 1 || routes[0].SourcePortIds[0] != 7 || routes[0].SinkPortId != 8 || !routes[0].IsExclusive || routes[1].SinkPortId != 9 || routes[1].IsExclusive {
		t.Fatalf("routes = %#v, error = %v", routes, err)
	}
	remote.data = data[:len(data)-1]
	if _, err := NewModuleProxy(remote).GetAudioRoutes(context.Background()); err == nil {
		t.Fatal("accepted a truncated sized body")
	}
}
