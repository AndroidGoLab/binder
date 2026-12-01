package parcel

import (
	"context"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestBinderReferenceUnknownProfileUsesHistoricalModernLayout checks fallback.
//
// Example: serialize a handle when a remote endpoint reports no API level.
func TestBinderReferenceUnknownProfileUsesHistoricalModernLayout(t *testing.T) {
	t.Parallel()
	p := New()
	require.NoError(t, p.WriteBinderReference(context.Background(), BinderReference{Kind: BinderReferenceRemote, Handle: 7}))
	require.Equal(t, []byte{0x85, 0x2a, 0x68, 0x73, 0x13, 0, 0, 0, 7, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 12, 0, 0, 0}, p.Data())
	p.SetPosition(0)
	got, err := p.ReadBinderReference()
	require.NoError(t, err)
	require.Equal(t, uint32(7), got.Handle)
}

// TestBinderReferenceVersionedStability checks Android 12 and 12L read framing.
//
// Example: a system Binder carries stability 12 in the most significant byte.
func TestBinderReferenceVersionedStability(t *testing.T) {
	t.Parallel()
	for _, api := range []int{31, 32} {
		for _, tc := range []struct {
			ref  BinderReference
			word uint32
		}{
			{BinderReference{}, 1},
			{BinderReference{Kind: BinderReferenceRemote, Handle: 7, Stability: 12}, 0x0c000001},
		} {
			p := New()
			p.SetTargetAPILevel(api)
			require.NoError(t, p.WriteBinderReference(context.Background(), tc.ref))
			require.Equal(t, tc.word, binary.LittleEndian.Uint32(p.Data()[24:]))
			p.WriteInt32(42)
			p.SetPosition(0)
			got, err := p.ReadBinderReference()
			require.NoError(t, err)
			require.Equal(t, tc.ref, got)
			next, err := p.ReadInt32()
			require.NoError(t, err)
			require.EqualValues(t, 42, next)
			binary.LittleEndian.PutUint32(p.Data()[24:], tc.word&^0xff)
			p.SetPosition(0)
			_, err = p.ReadBinderReference()
			require.Error(t, err)
			if err := p.Recycle(); err != nil {
				t.Errorf("recycling binder reference parcel: %v", err)
			}
		}
	}
}

func TestBinderReferenceWire(t *testing.T) {
	for _, tc := range []struct {
		name          string
		api           int
		ref           BinderReference
		typ, flags    uint32
		value, cookie uint64
		objects       []uint64
		stability     int32
	}{
		{"legacy null", 29, BinderReference{}, 0x73622a85, 0x113, 0, 0, nil, 0},
		{"legacy remote zero", 29, BinderReference{Kind: BinderReferenceRemote}, 0x73682a85, 0x113, 0, 0, []uint64{0}, 0},
		{"Android 11 null", 30, BinderReference{}, 0x73622a85, 0, 0, 0, nil, 0},
		{"Android 11 remote", 30, BinderReference{Kind: BinderReferenceRemote, Handle: 7}, 0x73682a85, 0x13, 7, 0, []uint64{0}, 12},
		{"modern null", 34, BinderReference{}, 0x73622a85, 0, 0, 0, nil, 0},
		{"modern remote", 34, BinderReference{Kind: BinderReferenceRemote, Handle: 7}, 0x73682a85, 0x13, 7, 0, []uint64{0}, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New()
			p.SetTargetAPILevel(tc.api)
			require.NoError(t, p.WriteBinderReference(context.Background(), tc.ref))
			p.WriteInt32(0x12345678)
			b := p.Data()
			require.Equal(t, tc.typ, binary.LittleEndian.Uint32(b))
			require.Equal(t, tc.flags, binary.LittleEndian.Uint32(b[4:]))
			require.Equal(t, tc.value, binary.LittleEndian.Uint64(b[8:]))
			require.Equal(t, tc.cookie, binary.LittleEndian.Uint64(b[16:]))
			require.Equal(t, tc.objects, p.Objects())
			size := 24
			if tc.api != 29 {
				size += 4
				require.Equal(t, tc.stability, int32(binary.LittleEndian.Uint32(b[24:])))
			}
			require.Len(t, b, size+4)
			p.SetPosition(0)
			got, err := p.ReadBinderReference()
			require.NoError(t, err)
			expected := tc.ref
			if tc.api != 29 && expected.Kind != BinderReferenceNull {
				expected.Stability = StabilitySystem
			}
			require.Equal(t, expected, got)
			sentinel, err := p.ReadInt32()
			require.NoError(t, err)
			require.Equal(t, int32(0x12345678), sentinel)
		})
	}
}

func TestBinderReferenceRejectsInvalid(t *testing.T) {
	p := New()
	p.SetTargetAPILevel(29)
	require.Error(t, p.WriteBinderReference(context.Background(), BinderReference{Kind: BinderReferenceLocal, Pointer: 1}))
	require.Empty(t, p.Data())
	require.Error(t, p.WriteBinderReference(context.Background(), BinderReference{Kind: 99}))
	_, err := p.ReadBinderReference()
	require.Error(t, err)
	p = FromBytes(make([]byte, 24))
	p.SetTargetAPILevel(34)
	_, err = p.ReadBinderReference()
	require.Error(t, err)
}

func TestBinderReferenceRejectsUnregisteredAndInvalidWire(t *testing.T) {
	p := New()
	p.SetTargetAPILevel(34)
	require.Error(t, p.WriteBinderReference(context.Background(), BinderReference{Kind: BinderReferenceLocal, Pointer: 1, Cookie: 1}))
	require.Empty(t, p.Data())
	for _, tc := range []struct {
		kind      uint32
		value     uint64
		stability uint32
		offsets   []uint64
	}{
		{0x73682a85, 42, 12, nil}, {0x73682a85, 42, 0, []uint64{0}}, {0x73682a85, 42, 99, []uint64{0}}, {0x73622a85, 0, 12, nil},
	} {
		b := make([]byte, 28)
		binary.LittleEndian.PutUint32(b, tc.kind)
		binary.LittleEndian.PutUint64(b[8:], tc.value)
		binary.LittleEndian.PutUint32(b[24:], tc.stability)
		q := FromBytesWithObjects(b, tc.offsets)
		q.SetTargetAPILevel(34)
		_, err := q.ReadBinderReference()
		require.Error(t, err)
	}
}

func TestBinderReferencePreservesDeclaredStability(t *testing.T) {
	for _, level := range []StabilityLevel{3, 12, 63} {
		p := New()
		p.SetTargetAPILevel(34)
		original := BinderReference{Kind: BinderReferenceRemote, Handle: 42, Stability: level}
		require.NoError(t, p.WriteBinderReference(context.Background(), original))
		require.Equal(t, uint32(level), binary.LittleEndian.Uint32(p.Data()[24:]))
		p.SetPosition(0)
		got, err := p.ReadBinderReference()
		require.NoError(t, err)
		require.Equal(t, original, got)
	}
}

type testLeaseOwner struct{}

func (testLeaseOwner) BinderPtr() uintptr { return 1 }
func (testLeaseOwner) Cookie() uintptr    { return 2 }

type testBinderLease struct{ released bool }

func (l *testBinderLease) Release() { l.released = true }

type testBinderContext struct{ lease *testBinderLease }

func (c *testBinderContext) AcquireLocalBinder(_ context.Context, owner RegisteredLocalBinder) (LocalBinderIdentity, BinderLease, error) {
	return LocalBinderIdentity{Pointer: owner.BinderPtr(), Cookie: owner.Cookie()}, c.lease, nil
}
func TestBinderReferenceLocalLease(t *testing.T) {
	for _, api := range []int{29, 34} {
		lease := new(testBinderLease)
		p := New()
		p.SetTargetAPILevel(api)
		p.SetBinderSerializationContext(&testBinderContext{lease})
		ref := BinderReference{Kind: BinderReferenceLocal, LocalOwner: testLeaseOwner{}}
		require.NoError(t, p.WriteBinderReference(context.Background(), ref))
		require.Equal(t, uint64(1), binary.LittleEndian.Uint64(p.Data()[8:]))
		require.Equal(t, uint64(2), binary.LittleEndian.Uint64(p.Data()[16:]))
		require.Equal(t, []uint64{0}, p.Objects())
		require.False(t, lease.released)
		require.NoError(t, p.Recycle())
		require.True(t, lease.released)
	}
}

func TestBinderReferenceLocalIdentityMismatchReleasesLease(t *testing.T) {
	lease := new(testBinderLease)
	p := New()
	p.SetTargetAPILevel(34)
	p.SetBinderSerializationContext(&testBinderContext{lease})
	err := p.WriteBinderReference(context.Background(), BinderReference{Kind: BinderReferenceLocal, Pointer: 9, LocalOwner: testLeaseOwner{}})
	require.Error(t, err)
	require.True(t, lease.released)
	require.Empty(t, p.Data())
	require.Empty(t, p.Objects())
}

type failingBinderContext struct{ lease *testBinderLease }

func (c *failingBinderContext) AcquireLocalBinder(context.Context, RegisteredLocalBinder) (LocalBinderIdentity, BinderLease, error) {
	return LocalBinderIdentity{}, c.lease, fmt.Errorf("registration failed")
}
func TestBinderReferenceAcquireErrorReleasesLease(t *testing.T) {
	lease := new(testBinderLease)
	p := New()
	p.SetTargetAPILevel(34)
	p.SetBinderSerializationContext(&failingBinderContext{lease})
	require.Error(t, p.WriteBinderReference(context.Background(), BinderReference{Kind: BinderReferenceLocal, LocalOwner: testLeaseOwner{}}))
	require.True(t, lease.released)
	require.Empty(t, p.Data())
}
