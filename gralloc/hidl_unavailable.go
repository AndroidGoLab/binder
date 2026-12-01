//go:build !(amd64 || arm64 || loong64 || mips64 || mips64le || ppc64 || ppc64le || riscv64 || s390x)

package gralloc

import (
	"context"
	"errors"

	gfx "github.com/AndroidGoLab/binder/android/hardware/graphics/common"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// hidlAvailable identifies targets with the 64-bit hwparcel wire ABI.
//
// Example: omit HIDL on Android ARM and continue to the dma-buf heap.
const hidlAvailable = false

// errHIDLUnavailable indicates that this target cannot use the 64-bit HIDL wire ABI.
//
// Example: report unavailable emulator mapper access on a 32-bit process.
var errHIDLUnavailable = errors.New("gralloc HIDL requires a 64-bit process")

// allocateHIDL reports that this target has no HIDL allocator.
//
// Example: a 32-bit build cannot open a HIDL allocator.
func allocateHIDL(
	_ context.Context,
	_, _ int32,
	_ gfx.PixelFormat,
	_ gfx.BufferUsage,
) (*Buffer, error) {
	return nil, errHIDLUnavailable
}

// allocateLegacyRGBA reports that this target has no legacy Binder capture allocator.
//
// Example: an ARM Android build requires a native backend for capture allocation.
func allocateLegacyRGBA(
	_ context.Context,
	_ *servicemanager.ServiceManager,
	_ int,
	_, _ int32,
	_ int,
) ([]*Buffer, error) {
	return nil, errors.New("legacy gralloc capture allocation requires a 64-bit process")
}

// GetMapper reports that this target has no HIDL mapper.
//
// Example: prefer native hardware buffer readback on Android ARM.
func GetMapper(context.Context) (Mapper, error) {
	return nil, errHIDLUnavailable
}
