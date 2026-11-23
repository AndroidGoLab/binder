package Logging

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestSessionInfoJavaWire preserves null strings and the following wire value.
//
// Example: nil SessionId and empty MethodPath have different encodings.
func TestSessionInfoJavaWire(t *testing.T) {
	t.Parallel()
	empty, owner := "", "o"
	p := parcel.New()
	defer
	// Release the test-owned parcel without hiding an earlier failure.
	//
	// Example: still report close failure after a failed wire assertion.
	func() {
		if err := p.Recycle(); err != nil {
			t.Errorf("recycling session info parcel: %v", err)
		}
	}()
	input := SessionInfo{MethodPath: &empty, OwnerInfo: &owner}
	require.NoError(t, input.MarshalParcel(context.Background(), p))
	require.Equal(t, []byte{255,255,255,255, 0,0,0,0, 0,0,0,0, 1,0,0,0, 'o',0,0,0}, p.Data())
	p.WriteInt32(0x5a5a5a5a)
	var result SessionInfo
	require.NoError(t, result.UnmarshalParcel(p))
	require.Equal(t, input, result)
	sentinel, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 0x5a5a5a5a, sentinel)
}
