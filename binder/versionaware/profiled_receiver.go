package versionaware

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// profiledReceiver supplies the transport's API level to callbacks.
type profiledReceiver struct {
	receiver  binder.TransactionReceiver
	transport *Transport
}

// Descriptor forwards the callback's interface descriptor.
func (r *profiledReceiver) Descriptor() string { return r.receiver.Descriptor() }

// ResolveMethod forwards the receiver's compiled declaration, not target DEX.
//
// Example: named calls to an AIDL stub use the codes its dispatch switch accepts.
func (r *profiledReceiver) ResolveMethod(
	ctx context.Context,
	descriptor binder.Descriptor,
	method binder.MethodName,
) (binder.MethodMetadata, error) {
	if resolver, ok := r.receiver.(binder.MethodResolver); ok {
		return resolver.ResolveMethod(ctx, descriptor, method)
	}
	return binder.MethodMetadata{}, binder.MethodResolutionError{Err: fmt.Errorf("binder: local receiver %q has no compiled method metadata", r.Descriptor())}
}

// OnTransaction applies the target profile without hiding reply provenance.
//
// Example: keep a forwarded Binder reply's namespace visible to local dispatch.
func (r *profiledReceiver) OnTransaction(
	ctx context.Context,
	code binder.TransactionCode,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	caps := r.transport.ProtocolCapabilities()
	profile := data.DisplayInfoWireProfile()
	if profile == parcel.DisplayInfoWireProfileUnknown {
		profile = caps.DisplayInfoWireProfile
		data.SetDisplayInfoWireProfile(profile)
	}
	features := data.WireFeatures()
	if features == nil {
		features = caps.WireFeatures
		data.SetWireFeatures(features)
	}
	data.SetTargetAPILevel(caps.APILevel)
	data.SetBinderSerializationContext(binder.NewBinderSerializationContext(r.transport))
	reply, err := r.receiver.OnTransaction(ctx, code, data)
	if reply != nil {
		reply.SetTargetAPILevel(caps.APILevel)
		if reply.DisplayInfoWireProfile() == parcel.DisplayInfoWireProfileUnknown {
			reply.SetDisplayInfoWireProfile(profile)
		}
		if reply.WireFeatures() == nil {
			reply.SetWireFeatures(features)
		}
		if reply.BinderSerializationContext() == nil && !reply.RequiresBinderNamespace() {
			reply.SetBinderSerializationContext(binder.NewBinderSerializationContext(r.transport))
		}
	}
	return reply, err
}
