package parcel

// StabilityLevel represents the binder stability level from
// android/binder/Stability.h, written as int32 after each
// flat_binder_object by Parcel::finishFlattenBinder.
type StabilityLevel int32

const (
	// StabilityUndeclared is the default stability for null binder objects.
	StabilityUndeclared = StabilityLevel(0)

	// StabilitySystem is the stability for system (non-VNDK) binder objects.
	// This matches getLocalLevel() in system builds.
	StabilitySystem = StabilityLevel(0b001100) // 12

	// StabilityVendor marks a binder declared stable in the vendor partition.
	//
	// Example: preserve a vendor reference's declared wire level.
	StabilityVendor = StabilityLevel(0b000011)

	// StabilityVintf marks a binder stable across system and vendor partitions.
	//
	// Example: preserve the declared level of a stable AIDL endpoint.
	StabilityVintf = StabilityLevel(0b111111)

	// stabilityWireVersion is the Android 12/12L representation version.
	//
	// Example: an Android 12 null binder carries version 1 and level 0.
	stabilityWireVersion = uint32(1)

	// stabilityWireLevelShift locates the level in the versioned representation.
	//
	// Example: system stability is encoded as 0x0c000001 on API 31.
	stabilityWireLevelShift = 24
)

// validNonNull reports whether a non-null binder declares a known stability.
//
// Example: reject a wire reference carrying the null binder stability.
func (s StabilityLevel) validNonNull() bool {
	switch s {
	case StabilityVendor, StabilitySystem, StabilityVintf:
		return true
	default:
		return false
	}
}
