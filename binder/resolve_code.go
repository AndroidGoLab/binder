package binder

import (
	"context"
	"errors"
)

// ErrUnknownDescriptor reports that the transport has no transaction table
// for an interface descriptor at all: no framework JAR scanned on the device
// and no compiled version table defines it. That alone does not prove the
// interface is stable; only callers that know it is (see
// ResolveCodeOrCompiled) may then use compiled codes.
var ErrUnknownDescriptor = errors.New("binder: no device transaction table for interface descriptor")

// ErrUnknownMethod reports a method missing from a known interface descriptor.
//
// Example: a stable interface may not fall back to a compiled code for a missing method.
var ErrUnknownMethod = errors.New("binder: no device transaction code for method")

// ResolveCodeOrCompiled resolves a method's transaction code through the
// remote's transport and uses compiled only when the transport reports
// ErrUnknownDescriptor. Generated proxies call it only for VintfStability
// interfaces, whose codes are frozen by versioned AIDL; every other
// interface resolves strictly through IBinder.ResolveCode. A known
// descriptor with a missing method still fails.
func ResolveCodeOrCompiled(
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
