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

// WriteBinderToParcel serializes a Binder using the destination parcel profile.
//
// Example: pass a local callback while retaining its registration lease.
func WriteBinderToParcel(
	ctx context.Context,
	p *parcel.Parcel,
	b IBinder,
	transport Transport,
) error {
	if p.BinderSerializationContext() == nil && transport != nil {
		p.SetBinderSerializationContext(NewBinderSerializationContext(transport))
	}
	ref := parcel.BinderReference{}
	if b != nil {
		if stub, ok := b.(*StubBinder); ok {
			ref.Kind = parcel.BinderReferenceLocal
			ref.LocalOwner = stub
		} else {
			ref.Kind = parcel.BinderReferenceRemote
			ref.Handle = b.Handle()
		}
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
	ref, err := p.ReadBinderReference()
	if err != nil {
		return nil, err
	}
	switch ref.Kind {
	case parcel.BinderReferenceNull:
		return nil, nil
	case parcel.BinderReferenceRemote:
		return NewProxyBinder(transport, identity, ref.Handle), nil
	case parcel.BinderReferenceLocal:
		if registry, ok := transport.(LocalBinderRegistry); ok {
			reg := registry.LookupLocalBinder(parcel.LocalBinderIdentity{Pointer: ref.Pointer, Cookie: ref.Cookie})
			if reg.Stub != nil {
				return reg.Stub, nil
			}
		}
		return nil, fmt.Errorf("binder: unknown local identity pointer %#x cookie %#x", ref.Pointer, ref.Cookie)
	default:
		return nil, fmt.Errorf("binder: unexpected reference kind %d", ref.Kind)
	}
}
