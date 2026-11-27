package app

import (
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// pixelHolderTail is the getContentProviderExternal("settings") reply tail
// captured on a Pixel 8 Pro (API 36) from the provider object to the end:
// provider handle 2, null connection, then three int32s.
const pixelHolderTail = "852a68730001000002000000000000000000000000000000" + "0c000000" +
	"852a6273000000000000000000000000000000000000000000000000" + "00000000" +
	"010000000000000000000000"

// handleObject is a flat_binder_object for a remote handle plus stability.
func handleObject(handle uint32) []byte {
	b := make([]byte, 28)
	binary.LittleEndian.PutUint32(b[0:], 0x73682a85)
	binary.LittleEndian.PutUint32(b[4:], 0x100)
	binary.LittleEndian.PutUint32(b[8:], handle)
	binary.LittleEndian.PutUint32(b[24:], 0x0c)
	return b
}

// nullObject is a null flat_binder_object plus undeclared stability; it is
// not recorded in the object table.
func nullObject() []byte {
	b := make([]byte, 28)
	binary.LittleEndian.PutUint32(b[0:], 0x73622a85)
	return b
}

func ints(values ...int32) []byte {
	b := make([]byte, 4*len(values))
	for i, v := range values {
		binary.LittleEndian.PutUint32(b[4*i:], uint32(v))
	}
	return b
}

// holderReply builds a reply body after the status header: presence 1,
// opaque ProviderInfo bytes (including words that look like a handle object
// but are not in the object table), then the given tail. objects are tail
// offsets of flattened binders.
func holderReply(tail []byte, objects ...int) *parcel.Parcel {
	head := ints(1)
	head = append(head, ints(0x73682a85, 0, 5, 0, 0, 0, 12, -1)...)
	offs := make([]uint64, len(objects))
	for i, o := range objects {
		offs[i] = uint64(len(head) + o)
	}
	p := parcel.FromBytesWithObjects(append(head, tail...), offs)
	p.SetTargetAPILevel(36)
	return p
}

func concat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func TestContentProviderHolderTail(t *testing.T) {
	t.Run("Pixel 8 Pro reply", func(t *testing.T) {
		tail, err := hex.DecodeString(pixelHolderTail)
		require.NoError(t, err)
		handle, err := readContentProviderHolderTail(holderReply(tail, 0))
		require.NoError(t, err)
		require.Equal(t, uint32(2), handle)
	})
	t.Run("two ints after a null connection", func(t *testing.T) {
		handle, err := readContentProviderHolderTail(holderReply(concat(handleObject(7), nullObject(), ints(1, 0)), 0))
		require.NoError(t, err)
		require.Equal(t, uint32(7), handle)
	})
	t.Run("non-null connection uses the second-to-last object", func(t *testing.T) {
		handle, err := readContentProviderHolderTail(holderReply(concat(handleObject(7), handleObject(9), ints(1, 0, 0)), 0, 28))
		require.NoError(t, err)
		require.Equal(t, uint32(7), handle)
	})
	t.Run("one int is an error", func(t *testing.T) {
		_, err := readContentProviderHolderTail(holderReply(concat(handleObject(7), nullObject(), ints(1)), 0))
		require.Error(t, err)
	})
	t.Run("a partial int is an error", func(t *testing.T) {
		_, err := readContentProviderHolderTail(holderReply(concat(handleObject(7), nullObject(), ints(1, 0), []byte{0}), 0))
		require.Error(t, err)
	})
	t.Run("null provider is an error", func(t *testing.T) {
		_, err := readContentProviderHolderTail(holderReply(concat(nullObject(), handleObject(9), ints(1, 0)), 28))
		require.Error(t, err)
		_, err = readContentProviderHolderTail(holderReply(concat(nullObject(), nullObject(), ints(1, 0))))
		require.Error(t, err)
	})
	t.Run("absent holder is no provider", func(t *testing.T) {
		p := parcel.FromBytes(ints(0))
		_, err := readContentProviderHolderTail(p)
		require.ErrorContains(t, err, "no provider")
	})
}
