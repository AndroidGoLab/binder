package binder

import (
	"context"

	"github.com/AndroidGoLab/binder/parcel"
)

// IBinder is the high-level interface to a remote Binder object.
type IBinder interface {
	MethodResolver
	Transact(
		ctx context.Context,
		code TransactionCode,
		flags TransactionFlags,
		data *parcel.Parcel,
	) (_reply *parcel.Parcel, _err error)

	// ResolveCode maps an AIDL interface descriptor and method name
	// to the correct TransactionCode for the target device.
	// Returns an error if the method cannot be resolved (unsupported
	// device version or unknown method); an error wrapping
	// ErrUnknownDescriptor means the device has no table for the
	// descriptor at all. Only stable interfaces may then fall back to
	// compiled codes (ResolveMethodOrCompiled).
	ResolveCode(
		ctx context.Context,
		descriptor string,
		method string,
	) (TransactionCode, error)

	LinkToDeath(ctx context.Context, recipient DeathRecipient) (_err error)
	UnlinkToDeath(ctx context.Context, recipient DeathRecipient) (_err error)
	IsAlive(ctx context.Context) bool
	Handle() uint32
	Cookie() uintptr
	Transport() VersionAwareTransport
	Identity() CallerIdentity
}
