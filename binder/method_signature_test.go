package binder

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/parcel"
)

func TestSignatureMatches(t *testing.T) {
	t.Run("identical", func(t *testing.T) {
		compiled := []string{"I", "Z", "Landroid/content/AttributionSource;"}
		device := []string{"I", "Z", "Landroid/content/AttributionSource;"}
		assert.True(t, SignatureMatches(compiled, device))
	})

	t.Run("different_length", func(t *testing.T) {
		compiled := []string{"I", "Z", "Landroid/content/AttributionSource;"}
		device := []string{"I", "Z"}
		assert.False(t, SignatureMatches(compiled, device))
	})

	t.Run("different_type", func(t *testing.T) {
		compiled := []string{"I", "Z"}
		device := []string{"I", "J"}
		assert.False(t, SignatureMatches(compiled, device))
	})

	t.Run("both_empty", func(t *testing.T) {
		assert.True(t, SignatureMatches(nil, nil))
	})
}

// TestWriteDeviceOnlyDefault checks the explicit default written for each
// type AIDL marshals by value and the error for every other descriptor.
func TestWriteDeviceOnlyDefault(t *testing.T) {
	ctx := context.Background()
	nullBinder := parcel.New()
	require.NoError(t, nullBinder.WriteBinderReference(ctx, parcel.BinderReference{}))
	for _, tc := range []struct {
		desc string
		want []byte
	}{
		{"I", le32(0)},
		{"Z", le32(0)},
		{"B", le32(0)},
		{"C", le32(0)},
		{"S", le32(0)},
		{"F", le32(0)},
		{"J", append(le32(0), le32(0)...)},
		{"D", append(le32(0), le32(0)...)},
		{"Ljava/lang/String;", le32(0xffffffff)},
		{"Landroid/os/IBinder;", nullBinder.Data()},
	} {
		p := parcel.New()
		require.NoError(t, WriteDeviceOnlyDefault(ctx, p, tc.desc), tc.desc)
		require.Equal(t, tc.want, p.Data(), tc.desc)
	}
	for _, desc := range []string{"Landroid/content/AttributionSource;", "[I", "Landroid/os/IInterface;", "V", ""} {
		p := parcel.New()
		err := WriteDeviceOnlyDefault(ctx, p, desc)
		require.ErrorIs(t, err, ErrSignatureMismatch, desc)
		require.Zero(t, p.Len(), desc)
	}
}

func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }
