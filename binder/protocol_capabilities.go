package binder

import "github.com/AndroidGoLab/binder/parcel"

// SurfaceComposerCapture identifies a selected native capture contract.
//
// Example: distinguish the Android 14 r35 contract from an unknown contract.
type SurfaceComposerCapture uint8

const (
	// SurfaceComposerCaptureUnknown means no capture contract was selected.
	SurfaceComposerCaptureUnknown SurfaceComposerCapture = iota
	// SurfaceComposerCaptureAndroid14R35 is the selected Android 14 r35 contract.
	SurfaceComposerCaptureAndroid14R35
)

// ProtocolCapabilities describes target-side protocol facts for a connection.
// Unknown facts have their zero values. It does not describe the kernel ioctl ABI.
//
// Example: inspect the API level and native layout of a remote target.
type ProtocolCapabilities struct {
	APILevel               int
	DisplayInfoWireProfile parcel.DisplayInfoWireProfile
	SurfaceComposerCapture SurfaceComposerCapture
	// WireFeatures overrides the target's aconfig/dexfield answers; nil uses
	// this process's own snapshots, which are the target's when running on-device.
	WireFeatures parcel.WireFeatures
}

// ProtocolCapabilitiesProvider supplies an immutable snapshot by value.
//
// Example: a remote endpoint reports the daemon's negotiated snapshot.
type ProtocolCapabilitiesProvider interface {
	// ProtocolCapabilities returns the connection or endpoint snapshot.
	//
	// Example: query a target before serializing a request.
	ProtocolCapabilities() ProtocolCapabilities
}

// ProtocolCapabilitiesFromBinder selects the endpoint snapshot before its transport.
// Provider presence is authoritative, even when its snapshot is unknown.
//
// Example: query a remote endpoint whose Transport method returns nil.
func ProtocolCapabilitiesFromBinder(b IBinder) ProtocolCapabilities {
	if b == nil {
		return ProtocolCapabilities{}
	}
	if provider, ok := b.(ProtocolCapabilitiesProvider); ok {
		return provider.ProtocolCapabilities()
	}
	if provider, ok := b.Transport().(ProtocolCapabilitiesProvider); ok {
		return provider.ProtocolCapabilities()
	}
	return ProtocolCapabilities{}
}
