package parcel

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type squashBody struct{ value int32 }

func (s *squashBody) MarshalParcel(_ context.Context, p *Parcel) error {
	skip, err := WriteSquashMarker(p, s)
	if err != nil || skip {
		return err
	}
	p.WriteInt32(s.value)
	return nil
}

func (s *squashBody) UnmarshalParcel(p *Parcel) error {
	value, err := p.ReadInt32()
	s.value = value
	return err
}

type testSquashReader struct{}

func (testSquashReader) ReadUnsquashed(dst *squashBody, p *Parcel) error {
	return dst.UnmarshalParcel(p)
}

func TestSquashBodyIdentityAndRecycle(t *testing.T) {
	p := New()
	first, equal := &squashBody{17}, &squashBody{17}
	previous := p.EnableSquashing()
	for _, v := range []*squashBody{first, first, equal} {
		require.NoError(t, v.MarshalParcel(t.Context(), p))
	}
	p.RestoreSquashing(previous)
	p.WriteInt32(23)
	require.Equal(t, []byte{0, 0, 0, 0, 17, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 17, 0, 0, 0, 23, 0, 0, 0}, p.Data())
	a, err := ReadSquashed(p, nil, testSquashReader{})
	require.NoError(t, err)
	b, err := ReadSquashed(p, nil, testSquashReader{})
	require.NoError(t, err)
	c, err := ReadSquashed(p, nil, testSquashReader{})
	require.NoError(t, err)
	require.Same(t, a, b)
	require.NotSame(t, a, c)
	require.EqualValues(t, 17, c.value)
	n, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 23, n)

	require.NoError(t, p.Recycle())
	p.WriteInt32(9)
	p.WriteInt32(9)
	p.WriteInt32(8)
	p.SetPosition(8)
	_, err = ReadSquashed(p, nil, testSquashReader{})
	require.ErrorContains(t, err, "invalid squash read offset 8")
	p.SetPosition(7)
	_, err = ReadSquashed(p, nil, testSquashReader{})
	require.Error(t, err)
}

func TestJavaCreatorListRejectsUnknownFramingBeforeCount(t *testing.T) {
	t.Parallel()
	const unknown JavaListFraming = 255
	for _, trial := range []struct {
		name   string
		count  int32
		values []*squashBody
	}{
		{"null", -1, nil},
		{"empty", 0, []*squashBody{}},
	} {
		t.Run(trial.name, func(t *testing.T) {
			p := New()
			assert.Error(t, WriteJavaCreatorList(t.Context(), p, unknown, "", trial.values))
			assert.Empty(t, p.Data())

			p = New()
			p.WriteInt32(trial.count)
			_, err := ReadJavaCreatorList[squashBody, *squashBody](p, unknown, "")
			assert.Error(t, err)
			assert.Zero(t, p.Position())
		})
	}
}

func TestNullableStringCollectionWires(t *testing.T) {
	tag := "é"
	p := New()
	require.NoError(t, p.WriteString8Array(nil))
	require.NoError(t, p.WriteString8Array([]*string{}))
	require.NoError(t, p.WriteString8Array([]*string{&tag, nil}))
	require.NoError(t, p.WriteString16Set([]*string{&tag, nil}))
	p.WriteInt32(99)
	want := []byte{255, 255, 255, 255, 0, 0, 0, 0, 2, 0, 0, 0, 2, 0, 0, 0, 195, 169, 0, 0, 255, 255, 255, 255, 2, 0, 0, 0, 1, 0, 0, 0, 233, 0, 0, 0, 255, 255, 255, 255, 99, 0, 0, 0}
	require.Equal(t, want, p.Data())
	missing, err := p.ReadString8Array()
	require.NoError(t, err)
	require.Nil(t, missing)
	empty, err := p.ReadString8Array()
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)
	for _, read := range []func() ([]*string, error){p.ReadString8Array, p.ReadString16Set} {
		values, err := read()
		require.NoError(t, err)
		require.Equal(t, []*string{&tag, nil}, values)
	}
	n, err := p.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 99, n)
	malformed := FromBytes([]byte{9, 0, 0, 0})
	_, err = malformed.ReadString8Array()
	require.Error(t, err)
}
