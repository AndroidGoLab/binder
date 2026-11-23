package can

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestBusConfigUnionArmWire checks the defaults and the CLI-selectable native arm.
//
// Example: arm tag 1 followed by an ifname selector carries can0; omitted tags stay zero.
func TestBusConfigUnionArmWire(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		id BusConfigInterfaceId
		words []uint32
	}{
		{"default", BusConfigInterfaceId{}, []uint32{40, 0, 0, 1, 0, 1, 12, 0, 0, 0}},
		{"native", BusConfigInterfaceId{Tag: BusConfigInterfaceIdTagNativeif, Nativeif: NativeInterface{InterfaceId: NativeInterfaceInterfaceId{Ifname: "can0"}}}, []uint32{56, 0, 0, 1, 1, 1, 28, 1, 0, 4, 0x00610063, 0x0030006e, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := parcel.New()
			defer
			// Release the test-owned parcel without hiding an earlier failure.
			//
			// Example: still report close failure after a failed wire assertion.
			func() {
				if err := p.Recycle(); err != nil {
					t.Errorf("recycling bus configuration parcel: %v", err)
				}
			}()
			require.NoError(t, (&BusConfig{InterfaceId: tc.id}).MarshalParcel(context.Background(), p))
			var want []byte
			for _, word := range tc.words {
				want = binary.LittleEndian.AppendUint32(want, word)
			}
			require.Equal(t, want, p.Data())
		})
	}
}
