//go:build android && arm && cgo && binder_ahb_ndk

package gralloc

/*
#cgo LDFLAGS: -lnativewindow -ldl
#include <dlfcn.h>
#include <android/hardware_buffer.h>

struct native_handle;
typedef int (*ahb_clone_fn)(const AHardwareBuffer_Desc *, const struct native_handle *, int32_t, AHardwareBuffer **);

static void *resolve_ahb_clone(void) {
    return dlsym(RTLD_DEFAULT, "AHardwareBuffer_createFromHandle");
}

static int clone_ahb(void *fn, const AHardwareBuffer_Desc *desc,
                     const void *handle, int32_t method, AHardwareBuffer **out) {
    return ((ahb_clone_fn)fn)(desc, handle, method, out);
}
*/
import "C"

import (
	"errors"
	"sync"
	"unsafe"
)

// ahbHandle owns a reference obtained from the Android NDK.
//
// Example: keep an imported GraphicBuffer available for CPU readback.
type ahbHandle struct {
	ptr *C.AHardwareBuffer
}

// allocateAHB allocates a native buffer through the public NDK API.
//
// Example: allocate compositor output without invoking Go HIDL.
func allocateAHB(d ahbMetadata) (ahbHandle, error) {
	desc := C.AHardwareBuffer_Desc{
		width: C.uint32_t(d.width), height: C.uint32_t(d.height), layers: C.uint32_t(d.layers),
		format: C.uint32_t(d.format), usage: C.uint64_t(d.usage),
	}
	var ptr *C.AHardwareBuffer
	status := C.AHardwareBuffer_allocate(&desc, &ptr)
	if err := ahbCallError("AHardwareBuffer_allocate", int32(status), nil); err != nil {
		return ahbHandle{}, err
	}
	if ptr == nil {
		return ahbHandle{}, errors.New("AHardwareBuffer_allocate returned no buffer")
	}
	return ahbHandle{ptr: ptr}, nil
}

// arm32CloneSymbol caches optional native import capability independently of allocation.
//
// Example: report a missing system symbol without disabling AllocateRGBA.
var arm32CloneSymbol = sync.OnceValue(resolveARM32CloneSymbol)

// resolveARM32CloneSymbol looks up clone in the current linker namespace.
//
// Example: leave import unavailable when the namespace does not export the system symbol.
func resolveARM32CloneSymbol() unsafe.Pointer { return C.resolve_ahb_clone() }

// importAHB clones the borrowed native handle without transferring Go-owned descriptors.
//
// Example: import a structured capture without re-sending descriptors over a socket.
func importAHB(
	want ahbMetadata,
	raw []byte,
	fds []int32,
) (ahbHandle, error) {
	symbol := arm32CloneSymbol()
	if symbol == nil {
		return ahbHandle{}, errors.New("AHardwareBuffer import unavailable: AHardwareBuffer_createFromHandle is not visible in the linker namespace")
	}

	desc := C.AHardwareBuffer_Desc{
		width: C.uint32_t(want.width), height: C.uint32_t(want.height), layers: C.uint32_t(want.layers),
		format: C.uint32_t(want.format), usage: C.uint64_t(want.usage), stride: C.uint32_t(want.stride),
	}
	words := ahbCloneWords(raw, fds)
	var ptr *C.AHardwareBuffer
	status := C.clone_ahb(symbol, &desc, unsafe.Pointer(&words[0]), C.int32_t(ahbCloneHandle), &ptr)
	if err := ahbCallError("AHardwareBuffer_createFromHandle", int32(status), nil); err != nil {
		return ahbHandle{}, err
	}
	if ptr == nil {
		return ahbHandle{}, errors.New("AHardwareBuffer_createFromHandle returned no buffer")
	}
	h := ahbHandle{ptr: ptr}
	if err := validateClonedAHB(&h, want); err != nil {
		return ahbHandle{}, err
	}
	return h, nil
}

// describe returns the imported or allocated buffer's actual geometry and usage.
//
// Example: validate a received buffer's native stride before reading pixels.
func (h *ahbHandle) describe() (ahbMetadata, error) {
	var d C.AHardwareBuffer_Desc
	C.AHardwareBuffer_describe(h.ptr, &d)
	return ahbMetadata{
		width: uint32(d.width), height: uint32(d.height), layers: uint32(d.layers),
		format: uint32(d.format), stride: uint32(d.stride), usage: uint64(d.usage),
	}, nil
}

// sendHandle writes the native buffer export and its descriptors to a socket.
//
// Example: pass Android's flattened metadata to the shared Go transport.
func (h *ahbHandle) sendHandle(fd int) error {
	status := C.AHardwareBuffer_sendHandleToUnixSocket(h.ptr, C.int(fd))
	return ahbCallError("AHardwareBuffer_sendHandleToUnixSocket", int32(status), nil)
}

// lockRead opens CPU access after the caller has waited for the producer fence.
//
// Example: lock a screenshot for copying visible rows.
func (h *ahbHandle) lockRead(usage uint64) (unsafe.Pointer, error) {
	var pixels unsafe.Pointer
	status := C.AHardwareBuffer_lock(h.ptr, C.uint64_t(usage), -1, nil, &pixels)
	return pixels, ahbCallError("AHardwareBuffer_lock", int32(status), nil)
}

// unlock waits for CPU access to finish rather than returning a release fence.
//
// Example: safely reuse the buffer after all readback operations finish.
func (h *ahbHandle) unlock() error {
	status := C.AHardwareBuffer_unlock(h.ptr, nil)
	return ahbCallError("AHardwareBuffer_unlock", int32(status), nil)
}

// release drops the native reference once CPU access has finished.
//
// Example: discard a buffer after returning its last frame lease.
func (h *ahbHandle) release() error {
	C.AHardwareBuffer_release(h.ptr)
	h.ptr = nil
	return nil
}
