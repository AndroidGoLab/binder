//go:build android && arm64

package gralloc

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/go-webgpu/goffi/ffi"
	"github.com/go-webgpu/goffi/types"
)

const (
	// ahbCloneHandle selects AHardwareBuffer_createFromHandle's clone method.
	//
	// Example: the imported buffer must not take ownership of the supplied FDs.
	ahbCloneHandle int32 = 3
	// nativeHandleHeaderBytes is native_handle_t's version field, the header size.
	//
	// Example: submit a header followed by descriptor and integer words.
	nativeHandleHeaderBytes int32 = 12
)

// ahbDesc mirrors the Android AHardwareBuffer_Desc ABI.
//
// Example: describe an allocated RGBA buffer.
type ahbDesc struct {
	Width, Height, Layers, Format uint32
	Usage                         uint64
	Stride, Reserved              uint32
	Reserved2                     uint64
}

// ahbFunction retains a prepared native function call.
//
// Example: invoke the native lock function.
type ahbFunction struct {
	symbol unsafe.Pointer
	cif    types.CallInterface
}

// ahbHandle is an ARM64 native allocation and its FFI entry points.
//
// Example: keep the allocation valid across a failed release dispatch.
type ahbHandle struct {
	lib *ahbLibrary
	ptr unsafe.Pointer
}

// ahbLibrary holds native buffer entry points.
//
// Example: share one loaded library across allocations.
type ahbLibrary struct {
	handle                                          unsafe.Pointer
	allocate, describe, release, lock, unlock, send ahbFunction
}

// ahbOnce serializes process-wide library loading.
var ahbOnce sync.Once

// ahbLib holds the process-wide native entry points.
var ahbLib *ahbLibrary

// ahbErr records the first library loading failure.
var ahbErr error

// loadAHB loads and prepares the Android hardware buffer functions once.
//
// Example: reuse the prepared functions for multiple allocations.
func loadAHB() (*ahbLibrary, error) {
	ahbOnce.Do( // Initialize native symbols exactly once.
		//
		// Example: subsequent callers reuse the same entry points.
		func() {
			lib, err := ffi.LoadLibrary("libnativewindow.so")
			if err != nil {
				ahbErr = err
				return
			}
			l := &ahbLibrary{handle: lib}
			p, i, u := types.PointerTypeDescriptor, types.SInt32TypeDescriptor, types.UInt64TypeDescriptor
			defs := []struct {
				dst    *ahbFunction
				name   string
				result *types.TypeDescriptor
				args   []*types.TypeDescriptor
			}{
				{&l.allocate, "AHardwareBuffer_allocate", i, []*types.TypeDescriptor{p, p}},
				{&l.describe, "AHardwareBuffer_describe", types.VoidTypeDescriptor, []*types.TypeDescriptor{p, p}},
				{&l.release, "AHardwareBuffer_release", types.VoidTypeDescriptor, []*types.TypeDescriptor{p}},
				{&l.lock, "AHardwareBuffer_lock", i, []*types.TypeDescriptor{p, u, i, p, p}},
				{&l.unlock, "AHardwareBuffer_unlock", i, []*types.TypeDescriptor{p, p}},
				{&l.send, "AHardwareBuffer_sendHandleToUnixSocket", i, []*types.TypeDescriptor{p, i}},
			}
			for _, d := range defs {
				*d.dst, err = prepareAHBFunction(lib, d.name, d.result, d.args...)
				if err != nil {
					ahbErr = fmt.Errorf("%s: %w", d.name, err)
					return
				}
			}
			ahbLib = l
		})
	return ahbLib, ahbErr
}

// prepareAHBFunction loads an Android symbol and prepares its FFI signature.
//
// Example: resolve the native allocate function once for multiple buffers.
func prepareAHBFunction(
	lib unsafe.Pointer,
	name string,
	result *types.TypeDescriptor,
	args ...*types.TypeDescriptor,
) (ahbFunction, error) {
	symbol, err := ffi.GetSymbol(lib, name)
	if err != nil {
		return ahbFunction{}, err
	}
	f := ahbFunction{symbol: symbol}
	if err := ffi.PrepareCallInterface(&f.cif, types.DefaultCall, result, args); err != nil {
		return ahbFunction{}, err
	}
	return f, nil
}

// ahbCloneFunction caches the optional system API separately from allocation.
//
// Example: allocation remains available on an image that does not export clone.
var ahbCloneFunction = sync.OnceValues(
	// Load the clone entry point only when importing a received buffer.
	//
	// Example: the first screen capture pays lookup, not every frame.
	func() (ahbFunction, error) {
		lib, err := loadAHB()
		if err != nil {
			return ahbFunction{}, err
		}
		p, i := types.PointerTypeDescriptor, types.SInt32TypeDescriptor
		f, err := prepareAHBFunction(lib.handle, "AHardwareBuffer_createFromHandle", i, p, p, i, p)
		if err != nil {
			return ahbFunction{}, fmt.Errorf("AHardwareBuffer_createFromHandle: %w", err)
		}
		return f, nil
	},
)

// importAHB clones the platform handle while leaving caller FDs owned by Go.
//
// Example: import a received GraphicBuffer without private vendor knowledge.
func importAHB(
	d ahbMetadata,
	raw []byte,
	fds []int32,
) (ahbHandle, error) {
	clone, err := ahbCloneFunction()
	if err != nil {
		return ahbHandle{}, err
	}

	desc := ffiAHBDesc(d)
	intCount := (len(raw) - ahbMetadataHeaderSize) / 4
	handle := make([]int32, 3+len(fds)+intCount)
	handle[0], handle[1], handle[2] = nativeHandleHeaderBytes, int32(len(fds)), int32(intCount)
	copy(handle[3:], fds)
	for i := range intCount {
		handle[3+len(fds)+i] = int32(binary.LittleEndian.Uint32(raw[ahbMetadataHeaderSize+i*4:]))
	}

	var ptr unsafe.Pointer
	var status int32
	dp, h, out := unsafe.Pointer(&desc), unsafe.Pointer(&handle[0]), unsafe.Pointer(&ptr)
	method := ahbCloneHandle
	err = clone.call(unsafe.Pointer(&status), unsafe.Pointer(&dp), unsafe.Pointer(&h), unsafe.Pointer(&method), unsafe.Pointer(&out))
	runtime.KeepAlive(handle)
	runtime.KeepAlive(&desc)
	if err := ahbCallError("AHardwareBuffer_createFromHandle", status, err); err != nil {
		return ahbHandle{}, err
	}
	if ptr == nil {
		return ahbHandle{}, fmt.Errorf("AHardwareBuffer_createFromHandle returned no buffer")
	}
	return ahbHandle{lib: ahbLib, ptr: ptr}, nil
}

// call invokes a prepared function and returns FFI errors.
//
// Example: interpret an Android status separately from FFI errors.
func (f *ahbFunction) call(
	result unsafe.Pointer,
	args ...unsafe.Pointer,
) error {
	_, err := ffi.CallFunction(&f.cif, f.symbol, result, args)
	return err
}

// ffiAHBDesc converts Go metadata to the ARM64 native descriptor layout.
//
// Example: pass a description to the allocation function without assuming Go field order.
func ffiAHBDesc(d ahbMetadata) ahbDesc {
	return ahbDesc{
		Width: d.width, Height: d.height, Layers: d.layers,
		Format: d.format, Usage: d.usage, Stride: d.stride,
	}
}

// allocateAHB creates a native allocation and records its prepared entry points.
//
// Example: allocate an RGBA buffer through libnativewindow.
func allocateAHB(d ahbMetadata) (ahbHandle, error) {
	lib, err := loadAHB()
	if err != nil {
		return ahbHandle{}, fmt.Errorf("load AHardwareBuffer: %w", err)
	}

	desc := ffiAHBDesc(d)
	var ptr unsafe.Pointer
	var status int32
	dp, out := unsafe.Pointer(&desc), unsafe.Pointer(&ptr)
	err = lib.allocate.call(unsafe.Pointer(&status), unsafe.Pointer(&dp), unsafe.Pointer(&out))
	runtime.KeepAlive(&desc)
	if err := ahbCallError("AHardwareBuffer_allocate", status, err); err != nil {
		return ahbHandle{}, err
	}
	if ptr == nil {
		return ahbHandle{}, fmt.Errorf("AHardwareBuffer_allocate returned no buffer")
	}
	return ahbHandle{lib: lib, ptr: ptr}, nil
}

// describe returns the native allocation's actual geometry and usage.
//
// Example: use the allocator's padded stride rather than the requested width.
func (h *ahbHandle) describe() (ahbMetadata, error) {
	var d ahbDesc
	dp := unsafe.Pointer(&d)
	if err := h.lib.describe.call(nil, unsafe.Pointer(&h.ptr), unsafe.Pointer(&dp)); err != nil {
		return ahbMetadata{}, fmt.Errorf("AHardwareBuffer_describe: %w", err)
	}
	return ahbMetadata{width: d.Width, height: d.Height, layers: d.Layers, format: d.Format, stride: d.Stride, usage: d.Usage}, nil
}

// sendHandle writes the native buffer export and its descriptors to a socket.
//
// Example: obtain verified GraphicBuffer metadata for sending over Binder.
func (h *ahbHandle) sendHandle(fd int) error {
	fd32 := int32(fd)
	var status int32
	err := h.lib.send.call(unsafe.Pointer(&status), unsafe.Pointer(&h.ptr), unsafe.Pointer(&fd32))
	return ahbCallError("AHardwareBuffer_sendHandleToUnixSocket", status, err)
}

// lockRead opens CPU access after the caller has waited for the producer fence.
//
// Example: lock a screenshot for copying visible rows.
func (h *ahbHandle) lockRead(usage uint64) (unsafe.Pointer, error) {
	fence := int32(-1)
	var null, pixels unsafe.Pointer
	out := unsafe.Pointer(&pixels)
	var status int32
	err := h.lib.lock.call(unsafe.Pointer(&status), unsafe.Pointer(&h.ptr), unsafe.Pointer(&usage), unsafe.Pointer(&fence), unsafe.Pointer(&null), unsafe.Pointer(&out))
	return pixels, ahbCallError("AHardwareBuffer_lock", status, err)
}

// unlock finishes CPU access synchronously instead of returning a release fence.
//
// Example: safely reuse the buffer after all readback operations finish.
func (h *ahbHandle) unlock() error {
	var status int32
	var noFence unsafe.Pointer
	err := h.lib.unlock.call(unsafe.Pointer(&status), unsafe.Pointer(&h.ptr), unsafe.Pointer(&noFence))
	return ahbCallError("AHardwareBuffer_unlock", status, err)
}

// release drops the native reference once CPU access has finished.
//
// Example: retry if FFI could not dispatch the function.
func (h *ahbHandle) release() error {
	if err := h.lib.release.call(nil, unsafe.Pointer(&h.ptr)); err != nil {
		return fmt.Errorf("AHardwareBuffer_release: %w", err)
	}
	h.ptr = nil
	return nil
}
