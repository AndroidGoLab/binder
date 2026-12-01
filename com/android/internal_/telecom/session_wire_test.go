package telecom

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/telecom/Logging"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// sessionWireTransport retains an Abort request for fixture decoding.
//
// Example: Abort writes a presence marker followed by three Java strings.
type sessionWireTransport struct {
	binder.VersionAwareTransport
	wire []byte
}

// ResolveCode selects Abort for the fixture.
//
// Example: transaction 8 carries the Session.Info argument.
func (*sessionWireTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return TransactionIConnectionServiceAbort, nil
}

// ResolveMethodSignature uses the compiled signature.
//
// Example: the fixture sends both arguments in declared order.
func (*sessionWireTransport) ResolveMethodSignature(context.Context, string, string) []string {
	return nil
}

// Transact captures request bytes before the proxy recycles them.
//
// Example: the stub can decode the exact request sent by the proxy.
func (t *sessionWireTransport) Transact(_ context.Context, _ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
	t.wire = append([]byte(nil), p.Data()...)
	return nil, nil
}

// sessionWireReceiver records completed Abort dispatches.
//
// Example: a truncated session never invokes Abort.
type sessionWireReceiver struct {
	IConnectionService
	got   Logging.SessionInfo
	calls int
}

// Abort records the decoded session.
//
// Example: an absent Session.Info dispatches a zero value.
func (r *sessionWireReceiver) Abort(_ context.Context, _ string, info Logging.SessionInfo) error {
	r.got = info
	r.calls++
	return nil
}

// TestAbortSessionInfoWire verifies exact proxy payload and stub dispatch.
//
// Example: a present value has no size header, and a truncated one is rejected.
func TestAbortSessionInfoWire(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, m := "s", "m"
	info := Logging.SessionInfo{SessionId: &s, MethodPath: &m}
	tx := &sessionWireTransport{}
	p := NewConnectionServiceProxy(binder.NewProxyBinder(tx, binder.CallerIdentity{}, 1))
	require.NoError(t, p.Abort(ctx, "c", info))
	request := parcel.FromBytes(tx.wire)
	_, err := request.ReadInterfaceToken()
	require.NoError(t, err)
	callID, err := request.ReadString16()
	require.NoError(t, err)
	require.Equal(t, "c", callID)
	offset := request.Position()
	require.Equal(t, []byte{1, 0, 0, 0, 1, 0, 0, 0, 's', 0, 0, 0, 1, 0, 0, 0, 'm', 0, 0, 0, 255, 255, 255, 255}, tx.wire[offset:])
	impl := &sessionWireReceiver{}
	stub := &ConnectionServiceStub{Impl: impl}
	_, err = stub.OnTransaction(ctx, TransactionIConnectionServiceAbort, parcel.FromBytes(tx.wire))
	require.NoError(t, err)
	require.Equal(t, info, impl.got)
	absent := append(append([]byte(nil), tx.wire[:offset]...), 0, 0, 0, 0)
	_, err = stub.OnTransaction(ctx, TransactionIConnectionServiceAbort, parcel.FromBytes(absent))
	require.NoError(t, err)
	require.Equal(t, Logging.SessionInfo{}, impl.got)
	_, err = stub.OnTransaction(ctx, TransactionIConnectionServiceAbort, parcel.FromBytes(tx.wire[:offset+4]))
	require.Error(t, err)
	require.Equal(t, 2, impl.calls)
}

func (t *sessionWireTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
