package binder

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
	"github.com/facebookincubator/go-belt/tool/logger"

	aidlerrors "github.com/AndroidGoLab/binder/errors"
)

// ProxyBinder is a client-side handle to a remote Binder object.
// It delegates all operations to the underlying VersionAwareTransport.
type ProxyBinder struct {
	transport VersionAwareTransport
	identity  CallerIdentity
	handle    uint32
	stability parcel.StabilityLevel
}

// NewProxyBinder creates a new ProxyBinder for the given transport, identity, and handle.
// The transport must implement VersionAwareTransport (use
// versionaware.NewTransport to wrap a raw kernelbinder.Driver).
func NewProxyBinder(
	transport VersionAwareTransport,
	identity CallerIdentity,
	handle uint32,
) *ProxyBinder {
	return &ProxyBinder{
		transport: transport,
		identity:  identity,
		handle:    handle,
	}
}

// Transact sends a transaction to the remote Binder object.
// FlagAcceptFDs is always set, matching Android's IPCThreadState::transact()
// behavior, so that replies containing file descriptors are not rejected by
// the kernel.
func (b *ProxyBinder) Transact(
	ctx context.Context,
	code TransactionCode,
	flags TransactionFlags,
	data *parcel.Parcel,
) (_reply *parcel.Parcel, _err error) {
	flags |= FlagAcceptFDs
	logger.Tracef(ctx, "Transact(handle=%d, code=%d, flags=%d)", b.handle, code, flags)
	defer func() { logger.Tracef(ctx, "/Transact: %v", _err) }()

	reply, err := b.transport.Transact(ctx, b.handle, code, flags, data)
	var status *aidlerrors.TransactionStatusError
	if errors.As(err, &status) && status.Code == StatusUnknownTransaction {
		return nil, fmt.Errorf("%w: code %d: %w", ErrUnknownTransaction, code, err)
	}
	return reply, err
}

// ResolveCode returns the code from the same method metadata used by typed calls.
//
// Example: a numeric request builder can use the target code without a separate lookup authority.
func (b *ProxyBinder) ResolveCode(
	ctx context.Context,
	descriptor string,
	method string,
) (TransactionCode, error) {
	metadata, err := b.ResolveMethod(ctx, Descriptor(descriptor), MethodName(method))
	return metadata.Code, err
}

// ResolveMethod delegates to the handle's target-side method declarations.
//
// Example: use the target code and parameter layout for a generated request.
func (b *ProxyBinder) ResolveMethod(
	ctx context.Context,
	descriptor Descriptor,
	method MethodName,
) (MethodMetadata, error) {
	return b.transport.ResolveMethod(ctx, descriptor, method)
}

// LinkToDeath registers a DeathRecipient for this Binder object.
func (b *ProxyBinder) LinkToDeath(
	ctx context.Context,
	recipient DeathRecipient,
) (_err error) {
	logger.Tracef(ctx, "LinkToDeath(handle=%d)", b.handle)
	defer func() { logger.Tracef(ctx, "/LinkToDeath: %v", _err) }()

	return b.transport.RequestDeathNotification(ctx, b.handle, recipient)
}

// UnlinkToDeath unregisters a DeathRecipient for this Binder object.
func (b *ProxyBinder) UnlinkToDeath(
	ctx context.Context,
	recipient DeathRecipient,
) (_err error) {
	logger.Tracef(ctx, "UnlinkToDeath(handle=%d)", b.handle)
	defer func() { logger.Tracef(ctx, "/UnlinkToDeath: %v", _err) }()

	return b.transport.ClearDeathNotification(ctx, b.handle, recipient)
}

// IsAlive checks whether the remote Binder object is still alive via a ping transaction.
func (b *ProxyBinder) IsAlive(ctx context.Context) bool {
	data := parcel.New()
	defer
	// Release the request without changing the ping outcome.
	//
	// Example: a live remote remains alive if parcel disposal fails.
	func() {
		ReportParcelRecycleError(ctx, nil, "ProxyBinder.IsAlive ping", "request", data.Recycle())
	}()

	reply, err := b.transport.Transact(ctx, b.handle, PingTransaction, 0, data)
	if reply != nil && reply != data {
		ReportParcelRecycleError(ctx, nil, "ProxyBinder.IsAlive ping", "reply", reply.Recycle())
	}
	return err == nil
}

// Handle returns the kernel-level handle for this Binder object.
func (b *ProxyBinder) Handle() uint32 {
	return b.handle
}

// Cookie returns 0 for remote proxies (only local stubs have a cookie).
func (b *ProxyBinder) Cookie() uintptr {
	return 0
}

// Transport returns the underlying VersionAwareTransport used by this ProxyBinder.
func (b *ProxyBinder) Transport() VersionAwareTransport {
	return b.transport
}

// Identity returns the caller identity associated with this ProxyBinder.
func (b *ProxyBinder) Identity() CallerIdentity {
	return b.identity
}

// Verify ProxyBinder implements IBinder.
var _ IBinder = (*ProxyBinder)(nil)
