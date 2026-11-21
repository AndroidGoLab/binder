package core

import (
 "testing"

 "github.com/AndroidGoLab/binder/parcel"
 "github.com/stretchr/testify/require"
)

// TestStreamDescriptorCommandTagRejectsTruncation checks the full wire discriminant.
//
// Example: 256 must not wrap to tag zero.
func TestStreamDescriptorCommandTagRejectsTruncation(t *testing.T) {
 t.Parallel()
 var p parcel.Parcel
 p.WriteInt32(256)
 p.WriteInt32(0)
 var value StreamDescriptorCommand
 require.ErrorContains(t, value.UnmarshalParcel(&p), "unknown union tag 256")
}
