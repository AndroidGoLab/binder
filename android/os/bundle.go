package os

import (
	"context"

	"github.com/AndroidGoLab/binder/android/os/types"
	"github.com/AndroidGoLab/binder/parcel"
)

// Bundle is android.os.Bundle; its codec lives in android/os/types so that
// packages split out to break import cycles share the same type.
type Bundle = types.Bundle

// BundleEntry is one key/value pair of a Bundle.
type BundleEntry = types.BundleEntry

// BundleList is a java.util.List Bundle value.
type BundleList = types.BundleList

// ReadBundle reads a Bundle as Parcel.readBundle does: a length of -1 is null.
func ReadBundle(p *parcel.Parcel) (*Bundle, error) {
	return types.ReadBundle(p)
}

// WriteBundle writes a Bundle as Parcel.writeBundle does: nil is -1.
func WriteBundle(ctx context.Context, p *parcel.Parcel, b *Bundle) error {
	return types.WriteBundle(ctx, p, b)
}
