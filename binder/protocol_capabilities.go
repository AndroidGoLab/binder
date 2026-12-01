package binder

import "github.com/AndroidGoLab/binder/parcel"

// SurfaceComposerCapture identifies a selected native by-ID capture contract.
//
// Example: distinguish the Android 14 r35 contract from an unknown contract.
type SurfaceComposerCapture uint8

const (
	// SurfaceComposerCaptureUnknown means no capture contract was selected.
	SurfaceComposerCaptureUnknown SurfaceComposerCapture = iota
	// SurfaceComposerCaptureAndroid14R35 is the selected Android 14 r35 contract.
	SurfaceComposerCaptureAndroid14R35
	// SurfaceComposerCaptureStructured uses sized CaptureArgs and a gain-map trailer.
	//
	// Example: encode a capture request on a verified Android 16 build.
	SurfaceComposerCaptureStructured
	// SurfaceComposerCaptureStructuredWithBlur also reports captured blur layers.
	//
	// Example: decode the additional boolean before the captured dataspace.
	SurfaceComposerCaptureStructuredWithBlur
)

// CaptureDisplayByIDCode returns the verified native transaction or zero if unknown.
// The caller must marshal the selected profile, not a compiled legacy binding.
//
// Example: send the transaction from the profile-aware synchronous capture API.
func (p SurfaceComposerCapture) CaptureDisplayByIDCode() TransactionCode {
	switch p {
	case SurfaceComposerCaptureAndroid14R35:
		return 26
	case SurfaceComposerCaptureStructured, SurfaceComposerCaptureStructuredWithBlur:
		return 27
	default:
		return 0
	}
}

// ProtocolCapabilities describes target-side protocol facts for a connection.
// Unknown facts have their zero values. It does not describe the kernel ioctl ABI.
//
// Example: inspect the API level and native layout of a remote target.
type ProtocolCapabilities struct {
	APILevel               int
	DisplayInfoWireProfile parcel.DisplayInfoWireProfile
	SurfaceComposerCapture SurfaceComposerCapture
	// WireFeatures answers the target's wire features (aconfig flags, dex
	// fields); nil means none are known, so feature-gated codecs fail.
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
