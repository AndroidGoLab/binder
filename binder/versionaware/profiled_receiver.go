package versionaware

import (
	"context"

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

// OnTransaction attaches the target profile to the request and reply.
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
	flags := data.AconfigFlags()
	if flags == nil {
		flags = caps.AconfigFlags
		data.SetAconfigFlags(flags)
	}
	data.SetTargetAPILevel(caps.APILevel)
	data.SetBinderSerializationContext(binder.NewBinderSerializationContext(r.transport))
	reply, err := r.receiver.OnTransaction(ctx, code, data)
	if reply != nil {
		reply.SetTargetAPILevel(caps.APILevel)
		if reply.DisplayInfoWireProfile() == parcel.DisplayInfoWireProfileUnknown {
			reply.SetDisplayInfoWireProfile(profile)
		}
		if reply.AconfigFlags() == nil {
			reply.SetAconfigFlags(flags)
		}
		reply.SetBinderSerializationContext(binder.NewBinderSerializationContext(r.transport))
	}
	return reply, err
}
