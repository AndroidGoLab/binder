package binder

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/facebookincubator/go-belt/tool/logger"
)

// StubBinder is a server-side IBinder that wraps a TransactionReceiver.
// When passed as a binder parameter in a proxy method, it is written
// as a local binder object (BINDER_TYPE_BINDER) instead of a handle
// reference (BINDER_TYPE_HANDLE).
//
// The cookie is assigned lazily the first time the stub is registered
// with a Transport (see RegisterWithTransport).
type StubBinder struct {
	Receiver  TransactionReceiver
	transport Transport

	mu              sync.Mutex
	cookie          uintptr
	released        bool
	releaseErr      error
	leases          int
	drained         chan struct{}
	unregistering   bool
	unregisterDone  chan struct{}
	releaseComplete bool

	// nodeID is an opaque, process-unique kernel Binder node identity.
	nodeID uintptr
}

// ErrReleaseDuringDispatch means the local call still pins the registration.
//
// Example: retry Release from the owner after the callback returns.
var ErrReleaseDuringDispatch = errors.New("binder: release during local dispatch")

// localDispatchKey identifies a local call chain without setting caller credentials.
//
// Example: detect a receiver releasing its own registration.
type localDispatchKey struct{}

// localDispatch describes an active local call and its enclosing call, if any.
//
// Example: detect A -> B -> Release(A) as well as direct self-release.
type localDispatch struct {
	stub   *StubBinder
	parent *localDispatch
	active atomic.Bool
}

// localDispatchFromContext finds the current local call, if any.
//
// Example: preserve active pins across a nested Binder call.
func localDispatchFromContext(ctx context.Context) *localDispatch {
	dispatch, _ := ctx.Value(localDispatchKey{}).(*localDispatch)
	return dispatch
}

// Release prevents new leases and waits for existing leases before unregistering.
// Cancellation leaves the registration closed to new leases and permits retry.
//
// Example: release a callback after its request finishes.
func (s *StubBinder) Release(ctx context.Context) error {
	for dispatch := localDispatchFromContext(ctx); dispatch != nil; dispatch = dispatch.parent {
		if dispatch.stub == s && dispatch.active.Load() {
			return ErrReleaseDuringDispatch
		}
	}

	for {
		s.mu.Lock()
		s.released = true
		if s.releaseComplete {
			err := s.releaseErr
			s.mu.Unlock()
			return err
		}
		if s.leases != 0 || s.unregistering {
			wait := s.drained
			if s.unregistering {
				wait = s.unregisterDone
			}
			s.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if s.cookie == 0 {
			s.releaseComplete = true
			s.mu.Unlock()
			return nil
		}
		s.unregistering = true
		s.unregisterDone = make(chan struct{})
		transport, cookie := s.transport, s.cookie
		s.mu.Unlock()
		var err error
		switch unregister := transport.(type) {
		case ReceiverUnregisterer:
			err = unregister.UnregisterReceiver(ctx, cookie)
		case ReceiverUnregistererNoError:
			unregister.UnregisterReceiver(ctx, cookie)
		default:
			err = fmt.Errorf("binder: transport cannot unregister receiver")
		}
		s.mu.Lock()
		s.unregistering = false
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			s.releaseComplete = true
			s.releaseErr = err
		}
		close(s.unregisterDone)
		s.mu.Unlock()
		return err
	}
}

// serializationLease pins a registration until its idempotent release.
//
// Example: a parcel retains the lease through a transaction.
type serializationLease struct {
	stub *StubBinder
	once sync.Once
}

// Release drops this lease's registration pin once.
//
// Example: recycling a parcel releases its local Binder pins.
func (l *serializationLease) Release() {
	// Drop the pin at most once.
	//
	// Example: repeated parcel cleanup cannot decrement the count twice.
	l.once.Do(func() {
		l.stub.mu.Lock()
		defer l.stub.mu.Unlock()
		l.stub.leases--
		if l.stub.leases == 0 {
			close(l.stub.drained)
		}
	})
}

// registerOrAcquireSerializationLease pins a stub in the destination namespace.
//
// Example: register a callback atomically with its first parcel lease.
func (s *StubBinder) registerOrAcquireSerializationLease(ctx context.Context, t Transport) (*serializationLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.released || t == nil {
		return nil, fmt.Errorf("binder: local binder cannot register on this transport")
	}
	if s.cookie == 0 {
		cookie := s.registerReceiver(ctx, t)
		if cookie == 0 {
			return nil, fmt.Errorf("binder: receiver registration returned zero cookie")
		}
		s.cookie = cookie
		s.transport = t
	} else if !sameBinderTransport(s.transport, t) {
		return nil, fmt.Errorf("binder: local binder is registered on another transport")
	}
	if s.leases == 0 {
		s.drained = make(chan struct{})
	}
	s.leases++
	return &serializationLease{stub: s}, nil
}

// BinderTransportUnwrapper identifies wrappers that share their underlying Binder namespace.
//
// Example: a version-aware transport exposes the driver it wraps.
type BinderTransportUnwrapper interface {
	// UnderlyingBinderTransport returns the transport owning this namespace.
	//
	// Example: return the wrapped driver.
	UnderlyingBinderTransport() Transport
}

// sameBinderTransport compares the canonical owners of two Binder namespaces.
//
// Example: a driver and its version-aware wrapper share an identity.
func sameBinderTransport(a, b Transport) bool {
	// canonical resolves wrappers to a comparable namespace owner.
	//
	// Example: resolve a version-aware transport to its driver.
	canonical := func(t Transport) Transport {
		// Bound traversal also rejects malformed cyclic wrappers.
		for i := 0; i < 64; i++ {
			if t == nil {
				return nil
			}
			wrapper, ok := t.(BinderTransportUnwrapper)
			if !ok {
				if !reflect.ValueOf(t).Comparable() {
					return nil
				}
				return t
			}
			t = wrapper.UnderlyingBinderTransport()
		}
		return nil
	}
	a, b = canonical(a), canonical(b)
	return a != nil && b != nil && a == b
}

// nextLocalBinderIdentity assigns process-unique opaque Binder identities.
//
// Example: a new stub cannot reuse a released node's identity.
var nextLocalBinderIdentity atomic.Uintptr

// NewLocalBinderIdentity reserves a process-unique nonzero Binder identity.
//
// Example: reserve a receiver cookie that may also be used as a node key.
func NewLocalBinderIdentity() uintptr {
	for {
		old := nextLocalBinderIdentity.Load()
		if old == ^uintptr(0) {
			panic("binder: exhausted local binder node identities")
		}
		if nextLocalBinderIdentity.CompareAndSwap(old, old+1) {
			return old + 1
		}
	}
}

// NewStubBinder creates a StubBinder wrapping the given TransactionReceiver.
func NewStubBinder(
	receiver TransactionReceiver,
) *StubBinder {
	return &StubBinder{
		Receiver: receiver,
		nodeID:   NewLocalBinderIdentity(),
	}
}

// Transact calls the registered receiver directly, including for one-way calls.
// One-way calls discard the reply rather than scheduling an asynchronous RPC.
//
// Example: call a service retrieved from ServiceManager by its publisher.
func (s *StubBinder) Transact(
	ctx context.Context,
	code TransactionCode,
	flags TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	receiver, lease, err := s.acquireLocalDispatch()
	if err != nil {
		return nil, err
	}
	defer lease.Release()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dispatch := &localDispatch{stub: s, parent: localDispatchFromContext(ctx)}
	dispatch.active.Store(true)
	defer dispatch.active.Store(false)
	data.SetPosition(0)
	reply, err := receiver.OnTransaction(context.WithValue(ctx, localDispatchKey{}, dispatch), code, data)
	if flags&FlagOneway != 0 {
		if reply != nil && reply != data {
			ReportParcelRecycleError(ctx, &err, "local Transact", "one-way reply", reply.Recycle())
		}
		return nil, err
	}
	if reply != nil && reply != data {
		reply.SetPosition(0)
	}
	return reply, err
}

// acquireLocalDispatch pins a live registration and returns its profiled receiver.
//
// Example: release the registry lock before invoking a callback.
func (s *StubBinder) acquireLocalDispatch() (TransactionReceiver, *serializationLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	receiver := s.registeredReceiverLocked()
	if receiver == nil {
		return nil, nil, fmt.Errorf("binder: local stub is not available")
	}
	if s.leases == 0 {
		s.drained = make(chan struct{})
	}
	s.leases++
	return receiver, &serializationLease{stub: s}, nil
}

// registeredReceiverLocked resolves the scoped identity with the stub lock held.
//
// Example: a released local stub cannot be revived by lookup.
func (s *StubBinder) registeredReceiverLocked() TransactionReceiver {
	registry, ok := s.transport.(LocalBinderRegistry)
	if !ok || s.released || s.cookie == 0 {
		return nil
	}
	reg := registry.LookupLocalBinder(parcel.LocalBinderIdentity{Pointer: s.nodeID, Cookie: s.cookie})
	if reg.Stub != s {
		return nil
	}
	return reg.Receiver
}

// ownsRegistration reports whether the node is still open in this namespace.
//
// Example: reject a reference read while its owner is releasing it.
func (s *StubBinder) ownsRegistration(transport Transport) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.released && s.cookie != 0 && sameBinderTransport(s.transport, transport)
}

// ResolveMethod selects the compiled declaration of the registered receiver.
//
// Example: call a generated interface from its publishing process.
func (s *StubBinder) ResolveMethod(
	ctx context.Context,
	descriptor Descriptor,
	method MethodName,
) (MethodMetadata, error) {
	if err := ctx.Err(); err != nil {
		return MethodMetadata{}, MethodResolutionError{Err: err}
	}
	receiver := s.registeredReceiver()
	if receiver == nil {
		return MethodMetadata{}, MethodResolutionError{Err: fmt.Errorf("binder: local stub is not available")}
	}
	if resolver, ok := receiver.(MethodResolver); ok {
		return resolver.ResolveMethod(ctx, descriptor, method)
	}
	// Missing compiled metadata is not authoritative descriptor absence:
	// a numeric-only receiver cannot establish that fallback is safe.
	return MethodMetadata{}, MethodResolutionError{Err: fmt.Errorf("binder: local receiver %q has no compiled method metadata", receiver.Descriptor())}
}

// registeredReceiver snapshots the currently registered receiver.
//
// Example: run metadata resolution without holding the stub or registry lock.
func (s *StubBinder) registeredReceiver() TransactionReceiver {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registeredReceiverLocked()
}

// ResolveCode returns the code from the receiver's compiled declaration.
//
// Example: invoke older typed proxy call sites on a local endpoint.
func (s *StubBinder) ResolveCode(
	ctx context.Context,
	descriptor string,
	method string,
) (TransactionCode, error) {
	metadata, err := s.ResolveMethod(ctx, Descriptor(descriptor), MethodName(method))
	return metadata.Code, err
}

// LinkToDeath is a no-op for local stubs (they cannot die remotely).
func (s *StubBinder) LinkToDeath(
	_ context.Context,
	_ DeathRecipient,
) error {
	return nil
}

// UnlinkToDeath is a no-op for local stubs.
func (s *StubBinder) UnlinkToDeath(
	_ context.Context,
	_ DeathRecipient,
) error {
	return nil
}

// IsAlive always returns true for local stubs.
func (s *StubBinder) IsAlive(_ context.Context) bool {
	return true
}

// Handle returns 0 for local stubs. This is intentional: stubs are
// local objects and do not have a remote handle. Handle values are
// only meaningful for remote proxies (ProxyBinder). The value 0 is
// also used by ServiceManager's handle, but the two cannot be confused
// because a StubBinder is never used as a remote proxy.
func (s *StubBinder) Handle() uint32 {
	return 0
}

// Cookie returns the cookie assigned by RegisterWithTransport.
// Returns 0 if the stub has not been registered yet.
func (s *StubBinder) Cookie() uintptr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cookie
}

// BinderPtr returns the opaque identity used for the kernel Binder node.
//
// Example: write this identity into a local Binder object.
func (s *StubBinder) BinderPtr() uintptr {
	return s.nodeID
}

// Transport returns the VersionAwareTransport stored during
// RegisterWithTransport, or nil if the stub has not been registered
// or the stored transport does not implement VersionAwareTransport.
//
// Example: retrieve the transport associated with a registered stub.
func (s *StubBinder) Transport() VersionAwareTransport {
	s.mu.Lock()
	defer s.mu.Unlock()
	vat, _ := s.transport.(VersionAwareTransport)
	return vat
}

// Identity returns the default caller identity.
func (s *StubBinder) Identity() CallerIdentity {
	return DefaultCallerIdentity()
}

// RegisterWithTransport registers this stub's receiver with the given
// transport and stores the returned cookie. Subsequent calls are no-ops
// (the stub is only registered once). Returns the cookie.
//
// Example: register a callback before passing its stub to a proxy.
func (s *StubBinder) RegisterWithTransport(
	ctx context.Context,
	t Transport,
) uintptr {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.released {
		return s.cookie
	}
	if s.cookie != 0 {
		if !sameBinderTransport(s.transport, t) {
			logger.Warnf(ctx, "StubBinder.RegisterWithTransport called with a different transport; ignoring (already registered)")
		}
		return s.cookie
	}

	s.cookie = s.registerReceiver(ctx, t)
	s.transport = t
	return s.cookie
}

// registerReceiver publishes the local owner when the transport supports it.
//
// Example: old transports may still register callbacks without local lookup.
func (s *StubBinder) registerReceiver(ctx context.Context, t Transport) uintptr {
	if registry, ok := t.(LocalBinderRegistry); ok {
		return registry.RegisterLocalBinder(ctx, LocalBinderRegistration{Stub: s, Receiver: s.Receiver})
	}
	return t.RegisterReceiver(ctx, s.Receiver)
}

// Verify StubBinder implements IBinder.
var _ IBinder = (*StubBinder)(nil)
