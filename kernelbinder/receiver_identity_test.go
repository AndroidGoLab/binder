//go:build linux

package kernelbinder

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/com/example"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestReceiverCookiesNeverReused prevents dispatch to a later listener.
//
// Example: a removed callback's cookie is never assigned again.
func TestReceiverCookiesNeverReused(t *testing.T) {
	d := &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}
	d.readLoopOnce.Do(func() {})
	seen := make(map[uintptr]bool)
	for i := 0; i < 10000; i++ {
		cookie := d.RegisterReceiver(context.Background(), nil)
		require.NotZero(t, cookie)
		require.False(t, seen[cookie], "reused cookie %x", cookie)
		seen[cookie] = true
		d.UnregisterReceiver(context.Background(), cookie)
		require.Nil(t, d.lookupReceiver(cookie))
		if i%100 == 0 {
			runtime.GC()
		}
	}
}

// TestConcurrentRawAndStubIdentitiesStayDistinct covers concurrent allocation.
//
// Example: local stubs and raw listeners register on the same driver.
func TestConcurrentRawAndStubIdentitiesStayDistinct(t *testing.T) {
	// workers is the number of concurrent identity producers.
	//
	// Example: multiple services register listeners simultaneously.
	const workers = 16
	// perWorker is the number of identity pairs per producer.
	//
	// Example: exercise repeated allocation under contention.
	const perWorker = 100
	d := &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}
	d.readLoopOnce.Do(func() {})
	identities := make(chan uintptr, workers*perWorker*2)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		// Allocate both identity kinds concurrently to exercise the shared source.
		//
		// Example: independent services register callbacks at the same time.
		go func() {
			defer wg.Done()
			for range perWorker {
				identities <- binder.NewStubBinder(nil).BinderPtr()
				cookie := d.RegisterReceiver(context.Background(), nil)
				identities <- cookie
				d.UnregisterReceiver(context.Background(), cookie)
			}
		}()
	}
	wg.Wait()
	close(identities)
	seen := make(map[uintptr]bool)
	for id := range identities {
		require.NotZero(t, id)
		require.False(t, seen[id], "reused local Binder identity %x", id)
		seen[id] = true
	}
}

// TestRawReceiverAndStubNodeIdentitiesDoNotCollide exercises both node users.
//
// Example: a raw HIDL listener and a local stub share one Binder driver.
func TestRawReceiverAndStubNodeIdentitiesDoNotCollide(t *testing.T) {
	d := &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}
	d.readLoopOnce.Do(func() {})
	seen := make(map[uintptr]bool)
	for i := 0; i < 1000; i++ {
		stub := binder.NewStubBinder(nil)
		node := stub.BinderPtr()
		require.NotZero(t, node)
		require.False(t, seen[node])
		seen[node] = true
		require.Equal(t, node, stub.BinderPtr())
		cookie := d.RegisterReceiver(context.Background(), nil)
		require.NotZero(t, cookie)
		require.False(t, seen[cookie], "raw cookie collides with a stub node")
		seen[cookie] = true
		d.UnregisterReceiver(context.Background(), cookie)
		if i%100 == 0 {
			runtime.GC()
		}
	}
}

type localIdentityReceiver struct{}

func (localIdentityReceiver) Descriptor() string { return "test.ILocalRegistry" }

func (localIdentityReceiver) ResolveMethod(_ context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	if descriptor != "test.ILocalRegistry" {
		return binder.MethodMetadata{}, binder.ErrUnknownDescriptor
	}
	if method != "addTransactionCode" {
		return binder.MethodMetadata{}, binder.ErrUnknownMethod
	}
	return binder.MethodMetadata{Code: 10, Signature: []string{"I"}}, nil
}

func (localIdentityReceiver) OnTransaction(_ context.Context, code binder.TransactionCode, p *parcel.Parcel) (*parcel.Parcel, error) {
	n, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	reply := parcel.New()
	reply.WriteInt32(n + int32(code))
	return reply, nil
}

type localReferenceTransport struct {
	*Driver
}

func (*localReferenceTransport) APILevel() int { return 34 }

func (*localReferenceTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return 0, binder.ErrUnknownDescriptor
}

func (*localReferenceTransport) ResolveMethodSignature(context.Context, string, string) []string {
	return nil
}

func (*localReferenceTransport) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return binder.MethodMetadata{}, binder.ErrUnknownDescriptor
}

func TestLocalReferenceRoundTripRetainsNamespaceAndStability(t *testing.T) {
	t.Parallel()

	d := &localReferenceTransport{Driver: &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}}
	d.readLoopOnce.Do(func() {})
	other := &localReferenceTransport{Driver: &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}}
	other.readLoopOnce.Do(func() {})
	ctx := t.Context()
	stub := binder.NewStubBinder(localIdentityReceiver{})

	in, out := parcel.New(), parcel.New()
	in.SetTargetAPILevel(d.APILevel())
	out.SetTargetAPILevel(d.APILevel())
	in.SetBinderSerializationContext(binder.NewBinderSerializationContext(d))
	require.NoError(t, in.WriteBinderReference(ctx, parcel.BinderReference{
		Kind: parcel.BinderReferenceLocal, LocalOwner: stub, Stability: parcel.StabilityVintf,
	}))
	in.SetPosition(0)
	wire, err := in.ReadBinderReference()
	require.NoError(t, err)
	in.SetPosition(0)
	endpoint, err := binder.ReadBinderFromParcel(in, nil, binder.DefaultCallerIdentity())
	require.NoError(t, err)
	require.Error(t, binder.WriteBinderToParcel(ctx, out, endpoint, other))
	require.NoError(t, out.Recycle())
	out = parcel.New()
	out.SetTargetAPILevel(d.APILevel())
	require.NoError(t, binder.WriteBinderToParcel(ctx, out, endpoint, d))
	out.SetPosition(0)
	roundTrip, err := out.ReadBinderReference()
	require.NoError(t, err)
	wire.LocalOwner = nil
	require.Equal(t, wire, roundTrip)

	metadata, err := endpoint.(binder.MethodResolver).ResolveMethod(ctx, "test.ILocalRegistry", "addTransactionCode")
	require.NoError(t, err)
	require.Equal(t, []string{"I"}, metadata.Signature)
	p := parcel.New()
	p.WriteInt32(29)
	reply, err := endpoint.Transact(ctx, metadata.Code, 0, p)
	require.NoError(t, err)
	got, err := reply.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 39, got)
	require.NoError(t, reply.Recycle())
	require.NoError(t, p.Recycle())
	require.NoError(t, in.Recycle())
	require.NoError(t, out.Recycle())
	require.NoError(t, stub.Release(ctx))
}
func TestLocalBinderIdentityAndDispatch(t *testing.T) {
	ctx := context.Background()
	d := &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}
	d.readLoopOnce.Do(func() {})
	other := &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}
	other.readLoopOnce.Do(func() {})
	stub := binder.NewStubBinder(localIdentityReceiver{})
	cookie := stub.RegisterWithTransport(ctx, d)
	id := parcel.LocalBinderIdentity{Pointer: stub.BinderPtr(), Cookie: cookie}
	require.Same(t, stub, d.LookupLocalBinder(id).Stub)
	require.Nil(t, other.LookupLocalBinder(id).Stub)
	require.Nil(t, d.LookupLocalBinder(parcel.LocalBinderIdentity{Pointer: id.Pointer + 1, Cookie: cookie}).Stub)

	p := parcel.New()
	p.WriteInt32(29)
	reply, err := stub.Transact(ctx, 10, 0, p)
	require.NoError(t, err)
	n, err := reply.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 39, n)

	require.NoError(t, stub.Release(ctx))
	require.Nil(t, d.LookupLocalBinder(id).Stub)
	_, err = stub.Transact(ctx, 10, 0, p)
	require.Error(t, err)
}

type localReleasingReceiver struct {
	stub       *binder.StubBinder
	releaseErr error
	calls      int
}

func (*localReleasingReceiver) Descriptor() string { return "test.IReleasingReceiver" }

func (r *localReleasingReceiver) OnTransaction(_ context.Context, _ binder.TransactionCode, _ *parcel.Parcel) (*parcel.Parcel, error) {
	r.calls++
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	r.releaseErr = r.stub.Release(ctx)
	reply := parcel.New()
	reply.WriteInt32(42)
	return reply, nil
}

func TestLocalBinderOnewaySelfReleaseCanBeRetried(t *testing.T) {
	t.Parallel()

	d := &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}
	d.readLoopOnce.Do(func() {})
	receiver := &localReleasingReceiver{}
	stub := binder.NewStubBinder(receiver)
	receiver.stub = stub
	ctx := t.Context()
	cookie := stub.RegisterWithTransport(ctx, d)

	p := parcel.New()
	t.Cleanup(func() { require.NoError(t, p.Recycle()) })
	reply, err := stub.Transact(ctx, binder.FirstCallTransaction, binder.FlagOneway, p)
	require.NoError(t, err)
	require.Nil(t, reply)
	require.Equal(t, 1, receiver.calls)
	require.ErrorIs(t, receiver.releaseErr, binder.ErrReleaseDuringDispatch)
	id := parcel.LocalBinderIdentity{Pointer: stub.BinderPtr(), Cookie: cookie}
	require.Same(t, stub, d.LookupLocalBinder(id).Stub)
	require.NoError(t, stub.Release(ctx))
	require.Nil(t, d.LookupLocalBinder(id).Stub)
}

type generatedPing struct{}

func (generatedPing) Ping(context.Context) (string, error)                   { return "local pong", nil }
func (generatedPing) Echo(_ context.Context, message string) (string, error) { return message, nil }

func TestRediscoveredGeneratedBinderReservedAndAIDLTransactions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := &localReferenceTransport{Driver: &Driver{receivers: make(map[uintptr]binder.LocalBinderRegistration)}}
	d.readLoopOnce.Do(func() {})
	stub := example.NewPingServiceStub(generatedPing{}).AsBinder().(*binder.StubBinder)
	p := parcel.New()
	require.NoError(t, binder.WriteBinderToParcel(ctx, p, stub, d))
	p.SetPosition(0)
	endpoint, err := binder.ReadBinderFromParcel(p, d, binder.DefaultCallerIdentity())
	require.NoError(t, err)
	require.NoError(t, p.Recycle())
	require.True(t, endpoint.IsAlive(ctx))

	p = parcel.New()
	defer func() { require.NoError(t, p.Recycle()) }()
	descReply, err := endpoint.Transact(ctx, binder.InterfaceTransaction, 0, p)
	require.NoError(t, err)
	desc, err := descReply.ReadString16()
	require.NoError(t, err)
	require.Equal(t, string(example.DescriptorIPingService), desc)
	require.NoError(t, descReply.Recycle())

	pingReply, err := endpoint.Transact(ctx, binder.PingTransaction, 0, p)
	require.NoError(t, err)
	require.Empty(t, pingReply.Data())
	require.NoError(t, pingReply.Recycle())

	got, err := example.NewPingServiceProxy(endpoint).Ping(ctx)
	require.NoError(t, err)
	require.Equal(t, "local pong", got)

	require.NoError(t, stub.Release(ctx))
	require.False(t, endpoint.IsAlive(ctx))
	_, err = endpoint.Transact(ctx, binder.PingTransaction, 0, p)
	require.Error(t, err)
}
