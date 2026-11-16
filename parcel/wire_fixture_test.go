package parcel_test

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/accounts"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestAccountWireFixture checks a generated consumer against fixed UTF-16 parcel bytes.
//
// Example: exchange an account with a peer using Android's aligned string format.
func TestAccountWireFixture(t *testing.T) {
	t.Parallel()

	// Account.writeToParcel writes name, type, and accessId in this order:
	// https://android.googlesource.com/platform/frameworks/base/+/android-10.0.0_r1/core/java/android/accounts/Account.java
	// Parcel::writeString16 writes the UTF-16 length, terminator, and padding:
	// https://android.googlesource.com/platform/frameworks/native/+/android-10.0.0_r1/libs/binder/Parcel.cpp
	// Source-derived Android 10 bytes, not a device capture; strings use the
	// same 4-byte alignment on 32- and 64-bit Binder backends.
	fixture := []byte{
		3, 0, 0, 0, 'A', 0, 0x3d, 0xd8, 0, 0xde, 0, 0,
		1, 0, 0, 0, 't', 0, 0, 0,
		2, 0, 0, 0, 'i', 0, 'd', 0, 0, 0, 0, 0,
	}
	want := accounts.Account{Name: "A😀", Type: "t", AccessId: "id"}
	encoded := parcel.New()
	require.NoError(t, want.MarshalParcel(context.Background(), encoded))
	require.Equal(t, fixture, encoded.Data())

	decoded := parcel.FromBytes(fixture)
	var got accounts.Account
	require.NoError(t, got.UnmarshalParcel(decoded))
	require.Equal(t, want, got)
	require.Equal(t, len(fixture), decoded.Position())

	var truncated accounts.Account
	require.Error(t, truncated.UnmarshalParcel(parcel.FromBytes(fixture[:len(fixture)-1])))
}

// TestRecyclePreservesBorrowedSnapshots checks the lifetime of returned slices.
//
// Example: retain transaction bytes while reusing a parcel for a later request.
func TestRecyclePreservesBorrowedSnapshots(t *testing.T) {
	t.Parallel()

	p := parcel.New()
	p.WriteInt32(7)
	p.WriteStrongBinder(42)
	data := p.Data()
	objects := p.Objects()
	wantData := append([]byte(nil), data...)
	wantObjects := append([]uint64(nil), objects...)

	require.NoError(t, p.Recycle())
	p.WriteStrongBinder(99)
	p.WriteInt32(8)
	require.Equal(t, wantData, data)
	require.Equal(t, wantObjects, objects)
	require.NotEqual(t, wantData, p.Data())
}
