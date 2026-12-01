package gralloc

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/servicemanager"
)

// AllocateRGBA allocates buffers for a verified platform-specific capture ABI.
// The native backend supports API 29+ on Android arm64 without CGo and on
// Android arm with CGo, the Android NDK, and the binder_ahb_ndk build tag.
// Native import separately requires the system clone symbol to be visible.
//
// Example: allocate CPU-readable buffers for a virtual display.
func AllocateRGBA(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
	api int,
	width int32,
	height int32,
	count int,
) ([]*Buffer, error) {
	if nativeAHBAvailable {
		if api < 29 {
			return nil, fmt.Errorf("unsupported capture allocator API %d", api)
		}
		return allocateNativeRGBA(width, height, count)
	}
	return allocateLegacyRGBA(ctx, sm, api, width, height, count)
}
