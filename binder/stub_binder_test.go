package binder

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testReceiver struct {
	lastCode TransactionCode
}

func (r *testReceiver) Descriptor() string {
	return "test.ITestReceiver"
}

func (r *testReceiver) OnTransaction(
	_ context.Context,
	code TransactionCode,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	r.lastCode = code
	return parcel.New(), nil
}

func TestStubBinder_CookieZeroBeforeRegistration(t *testing.T) {
	receiver := &testReceiver{}
	stub := NewStubBinder(receiver)
	assert.Equal(t, uintptr(0), stub.Cookie())
}

func TestStubBinder_Handle(t *testing.T) {
	receiver := &testReceiver{}
	stub := NewStubBinder(receiver)
	assert.Equal(t, uint32(0), stub.Handle())
}

func TestStubBinder_IsAlive(t *testing.T) {
	receiver := &testReceiver{}
	stub := NewStubBinder(receiver)
	assert.False(t, stub.IsAlive(t.Context()))
}

func TestStubBinder_TransactReturnsError(t *testing.T) {
	receiver := &testReceiver{}
	stub := NewStubBinder(receiver)
	_, err := stub.Transact(context.Background(), 1, 0, parcel.New())
	require.Error(t, err)
}

func TestStubBinder_ImplementsIBinder(t *testing.T) {
	receiver := &testReceiver{}
	stub := NewStubBinder(receiver)

	var _ IBinder = stub
	assert.NotNil(t, stub)
}

func TestWriteBinderToParcel_ProxyBinder(t *testing.T) {
	t.Parallel()
	tr := &referenceTransport{}
	var absentTransport *referenceTransport
	for _, tc := range []struct {
		name        string
		endpoint    IBinder
		destination Transport
		kind        parcel.BinderReferenceKind
		valid       bool
	}{
		{"null", nil, nil, parcel.BinderReferenceNull, true},
		{"handle zero", NewProxyBinder(tr, DefaultCallerIdentity(), 0), tr, parcel.BinderReferenceRemote, true},
		{"foreign", NewProxyBinder(tr, DefaultCallerIdentity(), 42), &referenceTransport{}, 0, false},
		{"no destination", NewProxyBinder(tr, DefaultCallerIdentity(), 42), nil, 0, false},
		{"unbound", NewProxyBinder(nil, DefaultCallerIdentity(), 42), tr, 0, false},
		{"typed nil namespace", NewProxyBinder(absentTransport, DefaultCallerIdentity(), 42), absentTransport, 0, false},
		{"semantic endpoint", &syntheticEndpoint{}, tr, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := parcel.New()
			defer func() { require.NoError(t, p.Recycle()) }()
			err := WriteBinderToParcel(t.Context(), p, tc.endpoint, tc.destination)
			if !tc.valid {
				require.Error(t, err)
				require.Empty(t, p.Data())
				require.Empty(t, p.Objects())
				return
			}
			require.NoError(t, err)
			p.SetPosition(0)
			ref, err := p.ReadBinderReference()
			require.NoError(t, err)
			require.Equal(t, tc.kind, ref.Kind)
			require.Zero(t, ref.Handle)
		})
	}
}

type referenceTransport struct{ VersionAwareTransport }

type syntheticEndpoint struct{ IBinder }

func (*syntheticEndpoint) Handle() uint32 { return 0 }

func TestRemoteBinderReserializationRetainsStability(t *testing.T) {
	t.Parallel()

	in, out := parcel.New(), parcel.New()
	t.Cleanup(func() { require.NoError(t, in.Recycle()); require.NoError(t, out.Recycle()) })
	in.SetTargetAPILevel(34)
	out.SetTargetAPILevel(34)
	want := parcel.BinderReference{Kind: parcel.BinderReferenceRemote, Handle: 71, Stability: parcel.StabilityVintf}
	require.NoError(t, in.WriteBinderReference(t.Context(), want))
	in.SetPosition(0)
	tr := &referenceTransport{}
	endpoint, err := ReadBinderFromParcel(in, tr, DefaultCallerIdentity())
	require.NoError(t, err)
	require.NoError(t, WriteBinderToParcel(t.Context(), out, endpoint, tr))
	out.SetPosition(0)
	got, err := out.ReadBinderReference()
	require.NoError(t, err)
	require.Equal(t, want, got)
}
