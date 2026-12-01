package view

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// cancellationWireTransport returns a cancellation Binder and observes its use.
//
// Example: endCapture returns a remote handle on which Cancel can transact.
type cancellationWireTransport struct {
	binder.VersionAwareTransport
	testing  *testing.T
	null     bool
	canceled bool
}

// ResolveCode uses the fixture's sole transaction ordinal for each interface.
//
// Example: the transaction token distinguishes capture and cancellation.
func (*cancellationWireTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return binder.TransactionCode(1), nil
}

// ResolveMethodSignature selects the generated parameter layout.
//
// Example: no remote signature negotiation is needed for the fixture.
func (*cancellationWireTransport) ResolveMethodSignature(context.Context, string, string) []string {
	return nil
}

// Transact writes a status and StrongBinder, then validates the cancellation transaction.
//
// Example: Cancel addresses the handle returned by endCapture.
func (t *cancellationWireTransport) Transact(_ context.Context, handle uint32, _ binder.TransactionCode, flags binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
	wire := parcel.FromBytes(p.Data())
	descriptor, err := wire.ReadInterfaceToken()
	require.NoError(t.testing, err)
	switch descriptor {
	case DescriptorIScrollCaptureConnection:
		reply := parcel.New()
		binder.WriteStatus(reply, nil)
		if t.null {
			reply.WriteNullStrongBinder()
		} else {
			reply.WriteStrongBinder(42)
		}
		return reply, nil
	default:
		require.Equal(t.testing, "android.os.ICancellationSignal", descriptor)
		require.EqualValues(t.testing, 42, handle)
		require.EqualValues(t.testing, 1, flags&1)
		t.canceled = true
		return nil, nil
	}
}

// TestScrollCaptureReturnsCallableCancellation checks Binder framing and callable API.
//
// Example: a null handle remains nil instead of yielding a synthetic proxy.
func TestScrollCaptureReturnsCallableCancellation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	transport := &cancellationWireTransport{testing: t}
	proxy := NewScrollCaptureConnectionProxy(binder.NewProxyBinder(transport, binder.CallerIdentity{}, 1))
	cancellation, err := proxy.EndCapture(ctx)
	require.NoError(t, err)
	require.NotNil(t, cancellation)
	require.NoError(t, cancellation.Cancel(ctx))
	require.True(t, transport.canceled)
	transport.null = true
	cancellation, err = proxy.EndCapture(ctx)
	require.NoError(t, err)
	require.Nil(t, cancellation)
}

func (t *cancellationWireTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
