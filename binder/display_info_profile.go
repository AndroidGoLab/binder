package binder

import "github.com/AndroidGoLab/binder/parcel"

// DisplayInfoWireProfileFromBinder returns the selected endpoint profile.
//
// Example: decode DisplayInfo using the target's known layout.
func DisplayInfoWireProfileFromBinder(b IBinder) parcel.DisplayInfoWireProfile {
	return ProtocolCapabilitiesFromBinder(b).DisplayInfoWireProfile
}
