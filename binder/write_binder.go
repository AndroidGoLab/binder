package binder

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// BinderInterface exposes the Binder backing a generated interface.
//
// Example: serialize an optional callback interface.
type BinderInterface interface {
	// AsBinder returns the underlying Binder.
	//
	// Example: pass a callback to another process.
	AsBinder() IBinder
}

// InterfaceBinder returns a Binder from a nullable generated interface.
//
// Example: write a nil callback without invoking a method on it.
func InterfaceBinder(value BinderInterface) IBinder {
	if value == nil {
		return nil
	}
	return value.AsBinder()
}

// localBinderReference keeps non-default wire stability on a reference without
// changing the registration or the owner's default serialization.
//
// Example: reserialize a VINTF-stable reference to a locally published node.
type localBinderReference struct {
	*StubBinder
	stability parcel.StabilityLevel
}

// WriteBinderToParcel serializes a Binder using the destination parcel profile.
//
// Example: pass a local callback while retaining its registration lease.
func WriteBinderToParcel(
	ctx context.Context,
	p *parcel.Parcel,
	b IBinder,
	transport Transport,
) error {
	if bound, ok := p.BinderSerializationContext().(binderSerializationContext); ok {
		if transport != nil && !sameBinderTransport(bound.transport, transport) {
			return fmt.Errorf("binder: destination transport does not own the parcel's Binder namespace")
		}
		transport = bound.transport
	}
	if p.BinderSerializationContext() == nil && transport != nil {
		p.SetBinderSerializationContext(NewBinderSerializationContext(transport))
	}
	ref := parcel.BinderReference{}
	switch endpoint := b.(type) {
	case nil:
	case *StubBinder:
		ref.Kind = parcel.BinderReferenceLocal
		ref.LocalOwner = endpoint
	case *localBinderReference:
		ref.Kind = parcel.BinderReferenceLocal
		ref.LocalOwner = endpoint.StubBinder
		ref.Stability = endpoint.stability
	case *ProxyBinder:
		if transport != nil && endpoint.transport != nil && !sameBinderTransport(transport, endpoint.transport) {
			return fmt.Errorf("binder: remote handle belongs to another transport")
		}
		ref.Kind = parcel.BinderReferenceRemote
		ref.Handle = endpoint.Handle()
		ref.Stability = endpoint.stability
	default:
		ref.Kind = parcel.BinderReferenceRemote
		ref.Handle = endpoint.Handle()
	}
	return p.WriteBinderReference(ctx, ref)
}

// ReadBinderFromParcel decodes a nullable Binder without truncating identities.
//
// Example: resolve a local Binder only in the transport that owns its node.
func ReadBinderFromParcel(
	p *parcel.Parcel,
	transport VersionAwareTransport,
	identity CallerIdentity,
) (IBinder, error) {
	if bound, ok := p.BinderSerializationContext().(binderSerializationContext); ok {
		if transport != nil && !sameBinderTransport(bound.transport, transport) {
			return nil, fmt.Errorf("binder: source transport does not own the parcel's Binder namespace")
		}
		if transport == nil {
			transport, _ = bound.transport.(VersionAwareTransport)
		}
	}
	ref, err := p.ReadBinderReference()
	if err != nil {
		return nil, err
	}
	switch ref.Kind {
	case parcel.BinderReferenceNull:
		return nil, nil
	case parcel.BinderReferenceRemote:
		proxy := NewProxyBinder(transport, identity, ref.Handle)
		proxy.stability = ref.Stability
		return proxy, nil
	case parcel.BinderReferenceLocal:
		if registry, ok := transport.(LocalBinderRegistry); ok {
			reg := registry.LookupLocalBinder(parcel.LocalBinderIdentity{Pointer: ref.Pointer, Cookie: ref.Cookie})
			if reg.Receiver != nil && reg.Stub != nil && reg.Stub.ownsRegistration(transport) {
				if ref.Stability != parcel.StabilityUndeclared && ref.Stability != parcel.StabilitySystem {
					return &localBinderReference{StubBinder: reg.Stub, stability: ref.Stability}, nil
				}
				return reg.Stub, nil
			}
		}
		return nil, fmt.Errorf("binder: unknown local identity pointer %#x cookie %#x", ref.Pointer, ref.Cookie)
	default:
		return nil, fmt.Errorf("binder: unexpected reference kind %d", ref.Kind)
	}
}
