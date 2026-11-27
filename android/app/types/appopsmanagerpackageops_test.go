package types

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// javaPackageOps writes a PackageOps as AppOpsManager.PackageOps.writeToParcel
// does, with one OpEntry carrying one attributed entry (a length-prefixed
// VAL_PARCELABLE) and one OpEntry with a null map.
func javaPackageOps(t *testing.T) (*parcel.Parcel, []byte) {
	t.Helper()
	attributed := parcel.New()
	attributed.WriteInt32(parcel.ValParcelable)
	attributed.WriteInt32(0) // length placeholder
	start := attributed.Len()
	attributed.WriteString16("android.app.AppOpsManager$AttributedOpEntry")
	attributed.WriteInt32(42)
	attributed.WriteInt32(7)
	data := append([]byte(nil), attributed.Data()...)
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-start))

	p := parcel.New()
	p.WriteString16("com.example")
	p.WriteInt32(10123)
	p.WriteInt32(2)
	p.WriteInt32(26) // OP_CAMERA
	p.WriteInt32(0)  // MODE_ALLOWED
	p.WriteInt32(1)
	p.WriteInt32(parcel.ValString)
	p.WriteString16("tag")
	p.WriteRawBytes(data)
	p.WriteInt32(27)
	p.WriteInt32(1)
	p.WriteInt32(-1)         // null map
	p.WriteInt32(0x5a5a5a5a) // next value in the reply
	p.SetPosition(0)
	return p, data
}

func TestPackageOpsDecode(t *testing.T) {
	p, raw := javaPackageOps(t)
	var got AppOpsManagerPackageOps
	require.NoError(t, got.UnmarshalParcel(p))
	require.Equal(t, "com.example", got.PackageName)
	require.Equal(t, int32(10123), got.Uid)
	require.Len(t, got.Entries, 2)
	require.Equal(t, int32(26), got.Entries[0].Op)
	require.Equal(t, raw, got.Entries[0].AttributedOpEntries["tag"])
	require.Equal(t, int32(27), got.Entries[1].Op)
	require.Equal(t, int32(1), got.Entries[1].Mode)
	require.Nil(t, got.Entries[1].AttributedOpEntries)
	next, err := p.ReadInt32()
	require.NoError(t, err)
	require.Equal(t, int32(0x5a5a5a5a), next, "parcel not left after the PackageOps")

	out := parcel.New()
	require.NoError(t, got.MarshalParcel(context.Background(), out))
	require.True(t, bytes.HasPrefix(p.Data(), out.Data()), "round trip:\n got %x\nwant prefix of %x", out.Data(), p.Data())
}
