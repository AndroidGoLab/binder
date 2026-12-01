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

// Descriptor identifies an AIDL interface by its fully qualified name.
//
// Example: use the interface token android.os.IServiceManager for lookup.
type Descriptor string

// MethodName identifies a transaction by its AIDL method name.
//
// Example: resolve checkService on IServiceManager.
type MethodName string

// MethodMetadata pairs the selected transaction code and its parameter signature.
// A nil signature explicitly means unknown; a non-nil empty signature is zero parameters.
//
// Example: marshal a zero-argument transaction without writing parameters.
type MethodMetadata struct {
	Code      TransactionCode
	Signature []string
}

// MethodResolver resolves named transactions against one endpoint's declarations.
//
// Example: use a local stub's compiled declaration rather than inspecting target DEX.
type MethodResolver interface {
	// ResolveMethod returns code and signature from a single authority.
	//
	// Example: resolve before allocating a request parcel.
	ResolveMethod(context.Context, Descriptor, MethodName) (MethodMetadata, error)
}

// MethodResolutionError reports lookup failure (rather than authoritative absence).
//
// Example: do not fall back to compiled codes when reading target JARs failed.
type MethodResolutionError struct {
	Err error
}

// Error describes why the resolver could not complete its lookup.
//
// Example: include the failing source when returning an error to a proxy caller.
func (e MethodResolutionError) Error() string { return e.Err.Error() }

// Unwrap exposes the underlying local failure.
//
// Example: use errors.Is to identify the filesystem cause.
func (e MethodResolutionError) Unwrap() error { return e.Err }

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
