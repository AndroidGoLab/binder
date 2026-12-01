//go:build !android || !(arm64 || (arm && cgo && binder_ahb_ndk))

package gralloc

import "errors"

// nativeAHBAvailable identifies targets that have no compiled native binding.
//
// Example: select a verified legacy allocator on a non-Android 64-bit build.
const nativeAHBAvailable = false

// errNativeAHBUnavailable explains which build configurations can call the Android backend.
//
// Example: report unsupported readback when using a Linux build.
var errNativeAHBUnavailable = errors.New("AHardwareBuffer requires Android arm64 or Android arm built with CGo and binder_ahb_ndk")

// allocateNativeRGBA reports that this target has no native Android backend.
//
// Example: retain the platform-specific allocator on a Linux build.
func allocateNativeRGBA(
	_, _ int32,
	_ int,
) ([]*Buffer, error) {
	return nil, errNativeAHBUnavailable
}

// importNativeGraphicBuffer rejects native imports without the Android backend.
//
// Example: report unsupported readback when using a Linux build.
func importNativeGraphicBuffer(
	_ []byte,
	_, _ []int32,
) (nativeBuffer, error) {
	return nil, errNativeAHBUnavailable
}
