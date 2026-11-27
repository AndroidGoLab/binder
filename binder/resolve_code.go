package binder

import (
	"context"
	"errors"
)

// ErrUnknownDescriptor reports that the transport has no transaction table
// for an interface descriptor at all: the device's framework does not define
// it, so it is a native or stable AIDL interface (such as a HAL) whose codes
// are the compiled AIDL declaration order.
var ErrUnknownDescriptor = errors.New("binder: no device transaction table for interface descriptor")

// ResolveCode resolves a method's transaction code through the remote's
// transport, using compiled only when the transport reports
// ErrUnknownDescriptor. A known descriptor with a missing method still fails.
func ResolveCode(
	ctx context.Context,
	remote IBinder,
	descriptor string,
	method string,
	compiled TransactionCode,
) (TransactionCode, error) {
	code, err := remote.ResolveCode(ctx, descriptor, method)
	if errors.Is(err, ErrUnknownDescriptor) {
		return compiled, nil
	}
	return code, err
}
