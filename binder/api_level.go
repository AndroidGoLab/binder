package binder

// APILevelFromBinder returns the target API level, or zero if unknown.
//
// Example: select a target-specific request format.
func APILevelFromBinder(b IBinder) int {
	return ProtocolCapabilitiesFromBinder(b).APILevel
}
