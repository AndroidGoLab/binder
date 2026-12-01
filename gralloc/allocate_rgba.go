package gralloc

import (
	"context"
	"fmt"
	"runtime"

	"github.com/AndroidGoLab/binder/servicemanager"
)

// AllocateRGBA allocates buffers for a verified platform-specific capture ABI.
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
	if runtime.GOOS == "android" && runtime.GOARCH == "arm64" {
		if api < 29 {
			return nil, fmt.Errorf("unsupported capture allocator API %d", api)
		}
		return allocateNativeRGBA(width, height, count)
	}
	return allocateLegacyRGBA(ctx, sm, api, width, height, count)
}
