package content_test

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/android/content/types"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestIntentCopyPreservesWireSlots checks that the split copy writes the canonical layout.
//
// Example: a URI slot must not disappear between Action and Type.
func TestIntentCopyPreservesWireSlots(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var canonical, split parcel.Parcel
	require.NoError(t, (&content.Intent{Action: "action", Type: "text/plain"}).MarshalParcel(ctx, &canonical))
	require.NoError(t, (&types.Intent{Action: "action", Type: "text/plain"}).MarshalParcel(ctx, &split))
	require.Equal(t, canonical.Data(), split.Data())
}
