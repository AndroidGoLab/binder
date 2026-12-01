package binder

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/logger"
	"github.com/AndroidGoLab/binder/parcel"
)

// ReportParcelRecycleError joins a failed parcel disposal to a primary error,
// or logs it when the operation has already succeeded or cannot return an error.
// The caller retains ownership of the parcel and decides when to recycle it.
//
// Example: in deferred request cleanup, pass the named return error and the
// result of recycling the caller-owned request.
func ReportParcelRecycleError(
	ctx context.Context,
	primary *error,
	operation string,
	role string,
	recycleErr error,
) {
	if recycleErr == nil {
		return
	}
	if primary != nil && *primary != nil {
		*primary = errors.Join(*primary, fmt.Errorf("%s: recycle %s parcel: %w", operation, role, recycleErr))
		return
	}
	logger.Warnf(ctx, "%s: recycle %s parcel: %v", operation, role, recycleErr)
}

// ReceiverUnregisterer removes a receiver and reports cleanup errors.
//
// Example: a transport wrapper forwards errors from its inner transport.
type ReceiverUnregisterer interface {
	// UnregisterReceiver removes a callback and returns any cleanup error.
	//
	// Example: unregister a completed asynchronous request.
	UnregisterReceiver(context.Context, uintptr) error
}

// ReceiverUnregistererNoError removes a receiver without returning an error.
//
// Example: the kernel Binder driver provides this form.
type ReceiverUnregistererNoError interface {
	// UnregisterReceiver removes a callback.
	//
	// Example: unregister a kernel Binder receiver.
	UnregisterReceiver(context.Context, uintptr)
}

// ReceiverUnregisterCapability reports whether receiver removal is supported.
//
// Example: a wrapper reflects an unsupported inner transport.
type ReceiverUnregisterCapability interface {
	// CanUnregisterReceiver reports whether callback removal is available.
	//
	// Example: reject registration when cleanup is unavailable.
	CanUnregisterReceiver() bool
}

// LocalBinderRegistration keeps the published owner and the receiver that the
// transport dispatches to, which may wrap the owner's original receiver.
//
// Example: local and kernel-dispatched calls use the same target parcel profile.
type LocalBinderRegistration struct {
	Stub     *StubBinder
	Receiver TransactionReceiver
}

// LocalBinderRegistry registers and resolves local nodes in one transport namespace.
//
// Example: resolve a Binder node returned by ServiceManager to its original owner.
type LocalBinderRegistry interface {
	// RegisterLocalBinder publishes the owner and receiver under a new cookie.
	//
	// Example: the receiver is a target-profile adapter around the owner's implementation.
	RegisterLocalBinder(context.Context, LocalBinderRegistration) uintptr
	// LookupLocalBinder checks both words; the zero result denotes an unknown identity.
	//
	// Example: reject a stale or mismatched pointer/cookie pair.
	LookupLocalBinder(parcel.LocalBinderIdentity) LocalBinderRegistration
}

// Transport is the low-level interface to the Binder kernel driver.
// It is implemented by kernelbinder.Driver.
type Transport interface {
	Transact(
		ctx context.Context,
		handle uint32,
		code TransactionCode,
		flags TransactionFlags,
		data *parcel.Parcel,
	) (_reply *parcel.Parcel, _err error)

	AcquireHandle(ctx context.Context, handle uint32) (_err error)
	ReleaseHandle(ctx context.Context, handle uint32) (_err error)

	RegisterReceiver(
		ctx context.Context,
		receiver TransactionReceiver,
	) uintptr

	RequestDeathNotification(
		ctx context.Context,
		handle uint32,
		recipient DeathRecipient,
	) (_err error)

	ClearDeathNotification(
		ctx context.Context,
		handle uint32,
		recipient DeathRecipient,
	) (_err error)

	Close(ctx context.Context) (_err error)
}
