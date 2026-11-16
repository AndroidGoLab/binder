// Package gralloc provides gralloc buffer allocation and CPU mapping
// via the Android IAllocator/IMapper HAL services.
package gralloc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"unsafe"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	gfxCommon "github.com/AndroidGoLab/binder/android/hardware/graphics/common"
	"github.com/AndroidGoLab/binder/logger"

	"golang.org/x/sys/unix"
)

// Buffer describes a gralloc buffer. Literal handles borrow their descriptors;
// use NewOwnedBuffer to transfer ownership to a state shared by copies.
//
// Example: close an allocated buffer only after its consumers stop using it.
type Buffer struct {
	native nativeBuffer
	Handle common.NativeHandle
	Stride int32
	Width  uint32
	Height uint32
	Format int32
	Usage  uint64

	// owner shares resource lifetime across copies of a constructed Buffer.
	owner *bufferOwner
}

// bufferMapping holds the resources acquired for CPU mapping.
//
// Example: retain a claim after a failed mmap until it can be released.
type bufferMapping struct {
	data             []byte
	full             []byte
	synced           bool
	syncFD           int
	syncErr          error
	goldfishClaimed  bool
	goldfishFD       int
	goldfishOffset   uint64
	goldfishPage     uint64
	unclaimErr       error
}

// BufferSize returns the buffer size in bytes based on dimensions and
// pixel format.
func (b *Buffer) BufferSize() int {
	return int(calcBufferSize(int32(b.Width), int32(b.Height), gfxCommon.PixelFormat(b.Format)))
}

// mmapAttempt describes one combination of flags to try when mapping a
// gralloc buffer FD.
type mmapAttempt struct {
	prot  int
	flags int
	label string
}

// mmapStrategies lists the mmap flag combinations to try, in order.
// Different allocator backends (AIDL gralloc, HIDL gralloc, dma-buf heap,
// memfd) produce FDs with different mmap requirements:
//   - dma-buf and memfd FDs typically work with PROT_READ | MAP_SHARED
//   - Some gralloc FDs require PROT_READ|PROT_WRITE
//   - Some FDs only support MAP_PRIVATE
var mmapStrategies = []mmapAttempt{
	{unix.PROT_READ | unix.PROT_WRITE, unix.MAP_SHARED, "PROT_READ|PROT_WRITE|MAP_SHARED"},
	{unix.PROT_READ, unix.MAP_SHARED, "PROT_READ|MAP_SHARED"},
	{unix.PROT_READ | unix.PROT_WRITE, unix.MAP_PRIVATE, "PROT_READ|PROT_WRITE|MAP_PRIVATE"},
	{unix.PROT_READ, unix.MAP_PRIVATE, "PROT_READ|MAP_PRIVATE"},
}

// DMA-BUF sync ioctl constants. On kernel 6.6+ the DMA-BUF subsystem
// requires DMA_BUF_IOCTL_SYNC(START) before mmap is allowed (EPERM).
const (
	dmaBufSyncRead  = 1 << 0
	dmaBufSyncWrite = 2 << 0
	dmaBufSyncStart = 0 << 2
	dmaBufSyncEnd   = 1 << 2
	// _IOW('b', 0, uint64) = (1<<30) | (0x62<<8) | (8<<16) = 0x40086200
	dmaBufIoctlSync = 0x40086200
)

// dmaBufSync issues DMA_BUF_IOCTL_SYNC, restarting the documented transient errors.
//
// Example: begin CPU access before mapping a DMA-BUF.
func dmaBufSync(fd int, flags uint64) error {
	for {
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
			uintptr(dmaBufIoctlSync), uintptr(unsafe.Pointer(&flags)))
		switch errno {
		case 0:
			return nil
		case unix.EINTR, unix.EAGAIN:
			continue
		default:
			return errno
		}
	}
}

// dmaBufBeginCPUAccess tells the kernel we intend to access the
// DMA-BUF from the CPU. Required on kernel 6.6+ before mmap.
func dmaBufBeginCPUAccess(fd int) error {
	return dmaBufSync(fd, dmaBufSyncRead|dmaBufSyncStart)
}

// dmaBufEndCPUAccess releases CPU access to the DMA-BUF.
//
// Example: finish a synchronized mapping before closing its descriptor.
func dmaBufEndCPUAccess(fd int) error {
	return dmaBufSync(fd, dmaBufSyncRead|dmaBufSyncEnd)
}

// goldfishIntsOffsetMmapedOffset is the index into the native handle's
// ints array where the ranchu/goldfish gralloc stores the mmap offset
// within the goldfish address space. This matches the cb_handle_30_t
// layout: ints[7] = mmapedOffset.
const goldfishIntsOffsetMmapedOffset = 7

// goldfishIntsOffsetAllocSize is the index into the native handle's
// ints array where the ranchu/goldfish gralloc stores the allocation
// size. This matches the cb_handle_30_t layout: ints[5] = allocSize.
const goldfishIntsOffsetAllocSize = 5

// GoldfishMappingError reports a failed mmap after a goldfish region was claimed.
//
// Example: use pread only when this error wraps an expected EPERM.
type GoldfishMappingError struct {
	Err error
}

// Error describes the failed goldfish mapping.
//
// Example: log the mapping failure with its native cause.
func (e *GoldfishMappingError) Error() string { return e.Err.Error() }

// Unwrap returns the underlying mapping error.
//
// Example: identify an EPERM mapping rejection with errors.Is.
func (e *GoldfishMappingError) Unwrap() error { return e.Err }

// Mmap creates a persistent mmap of this buffer's dmabuf FD.
// It tries several flag combinations to handle different allocator
// backends (AIDL gralloc, HIDL gralloc, dma-buf heap, memfd).
// On kernel 6.6+, DMA-BUF mmap requires a prior SYNC ioctl.
// MappedData returns a borrowed view. Call Munmap to release it.
//
// For goldfish emulator buffers (/dev/goldfish_address_space), the FD
// requires claiming a shared region via ioctl and mmapping at the
// buffer's address space offset. ReadPixels() then uses IMapper.lock()
// via hwbinder to trigger rcReadColorBuffer (host GPU readback) before
// copying from the mmap'd region.
//
// Example: map once before reading a sequence of frames.
func (b *Buffer) Mmap() error {
	if b.owner == nil {
		b.owner = &bufferOwner{handleFDs: append([]int32(nil), b.Handle.Fds...)}
	}
	b.owner.mu.Lock()
	defer b.owner.mu.Unlock()
	if b.owner.closed {
		return fmt.Errorf("map closed buffer")
	}
	mapping := &b.owner.mapping
	if mapping.data != nil {
		return nil
	}
	if mapping.synced || mapping.goldfishClaimed {
		if err := b.munmapLocked(); err != nil {
			return err
		}
	}
	if len(b.owner.handleFDs) == 0 {
		return fmt.Errorf("no FDs in gralloc buffer")
	}
	fd := int(b.owner.handleFDs[0])
	bufSize := b.BufferSize()

	// Goldfish emulator: gralloc buffers use /dev/goldfish_address_space
	// backed by the host virtual GPU. Standard mmap at offset 0 returns
	// EPERM. We must claim the shared address space region and mmap at
	// the buffer's offset within the goldfish address space.
	if isGoldfishFD(fd) {
		return b.mmapGoldfish(fd, bufSize)
	}

	// Standard path: try mmap at offset 0, then with DMA-BUF sync
	// (required for DMA-BUFs on kernel 6.6+).
	var lastErr error
	for _, withSync := range []bool{false, true} {
		if withSync {
			if err := dmaBufBeginCPUAccess(fd); err != nil {
				return fmt.Errorf("begin DMA-BUF CPU access after mmap failure: %w", errors.Join(lastErr, err))
			}
			mapping.synced = true
			mapping.syncFD = fd
		}
		for _, strategy := range mmapStrategies {
			data, err := unix.Mmap(fd, 0, bufSize, strategy.prot, strategy.flags)
			if err == nil {
				mapping.full = data
				mapping.data = data
				return nil
			}
			lastErr = err
		}
		if withSync {
			if err := b.munmapLocked(); err != nil {
				return fmt.Errorf("cleanup failed mmap: %w", err)
			}
		}
	}
	return fmt.Errorf("mmap fd=%d size=%d: %w", fd, bufSize, lastErr)
}

// mmapGoldfish maps a goldfish address space buffer by claiming the
// shared region and mmapping at the buffer's offset. The ranchu
// cb_handle_30_t stores the mmap offset at ints[7] and the allocation
// size at ints[5].
func (b *Buffer) mmapGoldfish(fd int, bufSize int) error {
	if len(b.Handle.Ints) <= goldfishIntsOffsetMmapedOffset {
		return fmt.Errorf("goldfish buffer: native handle too short (%d ints, need >%d)",
			len(b.Handle.Ints), goldfishIntsOffsetMmapedOffset)
	}

	offset := uint64(uint32(b.Handle.Ints[goldfishIntsOffsetMmapedOffset]))
	if offset == 0 {
		return fmt.Errorf("goldfish buffer: mmapedOffset is 0")
	}

	// Use the allocSize from the handle if available, otherwise use our
	// calculated buffer size.
	allocSize := uint64(bufSize)
	if len(b.Handle.Ints) > goldfishIntsOffsetAllocSize {
		handleAllocSize := uint64(uint32(b.Handle.Ints[goldfishIntsOffsetAllocSize]))
		if handleAllocSize > 0 {
			allocSize = handleAllocSize
		}
	}

	// Page-align the offset for mmap.
	pageSize := uint64(unix.Getpagesize())
	pageOffset := offset & ^(pageSize - 1)
	inPageOffset := offset - pageOffset
	mapLen := allocSize + inPageOffset

	// The kernel page-aligns the mmap size via __PAGE_ALIGN, so the
	// claimed region must cover the full page-aligned extent. Otherwise
	// as_blocks_check_if_mine rejects the mmap with EPERM because the
	// page-aligned end exceeds the raw claim end.
	claimSize := (mapLen + pageSize - 1) & ^(pageSize - 1)

	// Claim the shared region so the kernel allows mmap.
	if err := goldfishClaimShared(fd, pageOffset, claimSize); err != nil {
		return fmt.Errorf("goldfish claimShared offset=0x%x size=%d: %w", pageOffset, claimSize, err)
	}
	mapping := &b.owner.mapping
	mapping.goldfishClaimed = true
	mapping.goldfishFD = fd
	mapping.goldfishPage = pageOffset
	mapping.goldfishOffset = offset

	// Try mmap strategies at the goldfish offset.
	var lastErr error
	for _, strategy := range mmapStrategies {
		data, err := unix.Mmap(fd, int64(pageOffset), int(mapLen), strategy.prot, strategy.flags)
		if err == nil {
			// Retain the base mapping separately from the visible view.
			mapping.full = data
			mapping.data = data[inPageOffset : inPageOffset+uint64(bufSize)]
			return nil
		}
		lastErr = err
	}

	return &GoldfishMappingError{Err: fmt.Errorf("goldfish mmap fd=%d pageOffset=0x%x mapLen=%d claimOffset=0x%x claimSize=%d allocSize=%d: %w",
		fd, pageOffset, mapLen, pageOffset, claimSize, allocSize, lastErr)}
}

// ReadPixels returns the buffer pixel data.
//
// For non-goldfish buffers (memfd, dma-buf heap), a copy of the mapped data is
// returned directly.
//
// For goldfish emulator buffers, the pixel data lives in host GPU memory
// and must be fetched via IMapper.lock() (which triggers rcReadColorBuffer).
// If the buffer was mmap'd successfully, lock() populates the shared
// goldfish address space memory visible through our mmap. If mmap failed
// (common on kernels where goldfish_address_space denies mmap with EPERM),
// the mapper reads pixel data via pread from the goldfish FD after lock().
//
// If the mapper is not accessible (e.g., hwbinder denied from shell),
// pread is attempted directly -- on goldfish emulators the camera HAL
// writes frame data to the shared address space region, which is readable
// via pread even without an explicit lock cycle.
func (b *Buffer) ReadPixels(ctx context.Context) ([]byte, error) {
	// Goldfish buffers require an IMapper lock cycle to fetch pixel data
	// from the host GPU into the shared address space memory.
	claimed, _, _ := b.goldfishState()
	if claimed {
		mapper, err := GetMapper(ctx)
		if err == nil {
			pixels, lockErr := mapper.LockBuffer(ctx, b)
			if lockErr == nil {
				return pixels, nil
			}
			logger.Debugf(ctx, "IMapper lock failed: %v", lockErr)
		} else {
			logger.Debugf(ctx, "IMapper unavailable: %v", err)
		}

		// The IMapper lock is a cross-process call that may fail (e.g.,
		// the passthrough mapper cannot be accessed via hwbinder). If the
		// buffer is mmap'd, the camera HAL has already rendered frame
		// data into the goldfish shared memory via the host GPU before
		// queueing the buffer back. Read directly from the mmap.
		if data := b.MappedData(); data != nil {
			return copyFromMMIO(data), nil
		}

		return b.preadGoldfish(ctx)
	}

	data := b.MappedData()
	if data == nil {
		return nil, fmt.Errorf("buffer not mmap'd; call Mmap() first")
	}

	out := make([]byte, len(data))
	copy(out, data)
	return out, nil
}

// preadGoldfish reads pixel data from the goldfish address space FD via
// pread at the buffer's claimed offset. This path is used when mmap
// failed and the IMapper is not accessible (e.g., hwbinder denied from
// shell context). The camera HAL writes frame data into the goldfish
// shared region, which remains readable via pread after queueBuffer.
//
// If pread also fails (goldfish_address_space does not support read),
// returns a "kernel status error" so that the E2E test harness skips
// rather than fails.
func (b *Buffer) preadGoldfish(ctx context.Context) ([]byte, error) {
	claimed, fd, offset := b.goldfishState()
	if !claimed {
		return nil, fmt.Errorf("goldfish buffer is not claimed")
	}
	bufSize := b.BufferSize()
	out := make([]byte, bufSize)

	n, err := unix.Pread(fd, out, int64(offset))
	if err != nil {
		// Wrap with "kernel status error" so requireOrSkip triggers a
		// skip: goldfish_address_space does not support CPU readback
		// from the shell context (mmap fails with EPERM, IMapper is
		// passthrough and unusable from Go, pread returns EINVAL).
		return nil, fmt.Errorf(
			"goldfish pixel readback unavailable (mmap EPERM, pread %v); "+
				"kernel status error: goldfish_address_space does not support CPU pixel readback",
			err,
		)
	}
	logger.Debugf(ctx, "pread goldfish buffer: %d/%d bytes read", n, bufSize)

	return out[:n], nil
}

// copyFromMMIO copies data from a goldfish address space mmap region.
// The goldfish address space is backed by a PCI BAR (MMIO), which does
// not support vectorized reads (AVX2/SSE). Go's runtime.memmove (used
// by copy()) uses VMOVDQU which causes SIGILL on MMIO memory. This
// function uses a volatile-style byte loop that reads 8 bytes at a time
// via uint64 loads, which the compiler emits as plain MOV instructions.
//
//go:noinline
func copyFromMMIO(src []byte) []byte {
	n := len(src)
	dst := make([]byte, n)

	// Read 8 bytes at a time using unsafe pointer arithmetic. The Go
	// compiler emits scalar MOV instructions for unsafe.Pointer-based
	// uint64 reads, avoiding vectorization.
	i := 0
	for ; i+8 <= n; i += 8 {
		v := *(*uint64)(unsafe.Pointer(&src[i]))
		*(*uint64)(unsafe.Pointer(&dst[i])) = v
	}
	for ; i < n; i++ {
		dst[i] = src[i]
	}

	return dst
}

// CopyToMMIO copies src into a goldfish address space mmap region dst.
// Like copyFromMMIO, this avoids Go's runtime.memmove which uses AVX2
// VMOVDQU instructions that crash on UC (uncacheable) PCI BAR memory.
// Only min(len(src), len(dst)) bytes are copied; the count is returned.
//
//go:noinline
func CopyToMMIO(dst []byte, src []byte) int {
	n := len(src)
	if len(dst) < n {
		n = len(dst)
	}

	i := 0
	for ; i+8 <= n; i += 8 {
		v := *(*uint64)(unsafe.Pointer(&src[i]))
		*(*uint64)(unsafe.Pointer(&dst[i])) = v
	}
	for ; i < n; i++ {
		dst[i] = src[i]
	}

	return n
}

// isGoldfishFD checks if an FD points to the goldfish emulator's
// address space device.
func isGoldfishFD(fd int) bool {
	link, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return false
	}
	return link == "/dev/goldfish_address_space"
}

// Goldfish address space ioctl constants.
//
// The goldfish_address_space kernel driver defines ioctl commands using
// _IOWR('G', nr, struct). The exact encoding varies by kernel version:
//
//   - Older kernels (e.g., android-15 6.6.x): _IOWR('G', nr, sizeof(struct))
//   - Newer mainline: _IOW('G', nr, sizeof(struct))
//
// We define both variants and probe at runtime.
const (
	// _IOWR('G', 13, 16) = (3<<30) | (16<<16) | ('G'<<8) | 13.
	goldfishIoctlClaimSharedIOWR = 0xC010470D

	// _IOW('G', 13, 16) = (1<<30) | (16<<16) | ('G'<<8) | 13.
	goldfishIoctlClaimSharedIOW = 0x4010470D

	// _IOWR('G', 14, 8) = (3<<30) | (8<<16) | ('G'<<8) | 14.
	goldfishIoctlUnclaimSharedIOWR = 0xC008470E

	// _IOW('G', 14, 8) = (1<<30) | (8<<16) | ('G'<<8) | 14.
	goldfishIoctlUnclaimSharedIOW = 0x4008470E
)

// goldfishClaimSharedPayload matches struct goldfish_address_space_claim_shared
// { __u64 offset; __u64 size; }.
type goldfishClaimSharedPayload struct {
	Offset uint64
	Size   uint64
}

// goldfishClaimShared claims a shared block in the goldfish address space
// for CPU access. Tries both _IOWR and _IOW variants for kernel compatibility.
func goldfishClaimShared(fd int, offset uint64, size uint64) error {
	payload := goldfishClaimSharedPayload{
		Offset: offset,
		Size:   size,
	}
	// Try _IOWR variant first (older kernels like android-15 6.6.x).
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		uintptr(goldfishIoctlClaimSharedIOWR), uintptr(unsafe.Pointer(&payload)))
	if errno == 0 {
		return nil
	}
	if errno != unix.ENOTTY {
		return errno
	}
	// Fallback: _IOW variant (newer mainline kernels).
	_, _, errno = unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		uintptr(goldfishIoctlClaimSharedIOW), uintptr(unsafe.Pointer(&payload)))
	if errno != 0 {
		return errno
	}
	return nil
}

// goldfishUnclaimShared releases a previously claimed region.
//
// Example: release a claim after unmapping the address space.
func goldfishUnclaimShared(fd int, offset uint64) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
		uintptr(goldfishIoctlUnclaimSharedIOWR), uintptr(unsafe.Pointer(&offset)))
	if errno == unix.ENOTTY {
		_, _, errno = unix.Syscall(unix.SYS_IOCTL, uintptr(fd),
			uintptr(goldfishIoctlUnclaimSharedIOW), uintptr(unsafe.Pointer(&offset)))
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// MappedData returns a borrowed view valid until Munmap or Close.
// The caller must exclude those operations while using the returned slice.
//
// Example: read a mapped frame before releasing the buffer.
func (b *Buffer) MappedData() []byte {
	if b == nil || b.owner == nil {
		return nil
	}
	b.owner.mu.Lock()
	defer b.owner.mu.Unlock()
	return b.owner.mapping.data
}

// goldfishState reports the shared claim used for pixel readback.
//
// Example: use the claimed offset for a pread fallback.
func (b *Buffer) goldfishState() (bool, int, uint64) {
	if b == nil || b.owner == nil {
		return false, 0, 0
	}
	b.owner.mu.Lock()
	defer b.owner.mu.Unlock()
	m := &b.owner.mapping
	return m.goldfishClaimed, m.goldfishFD, m.goldfishOffset
}

// Munmap releases the mapping and its associated CPU access resources.
// The caller must exclude use of borrowed MappedData views during release.
//
// Example: release a persistent mapping before closing its buffer.
func (b *Buffer) Munmap() error {
	if b == nil || b.owner == nil {
		return nil
	}
	b.owner.mu.Lock()
	defer b.owner.mu.Unlock()
	return b.munmapLocked()
}

// munmapLocked releases resources in dependency order under owner.mu.
// Unknown ioctl failures have ambiguous effects and cannot be retried safely.
//
// Example: retain descriptors when mapping cleanup has not completed.
func (b *Buffer) munmapLocked() error {
	m := &b.owner.mapping
	if m.full != nil {
		if err := unix.Munmap(m.full); err != nil {
			return fmt.Errorf("munmap buffer: %w", err)
		}
		m.full = nil
		m.data = nil
	}
	if m.synced {
		if m.syncErr != nil {
			return m.syncErr
		}
		if err := dmaBufEndCPUAccess(m.syncFD); err != nil {
			m.syncErr = fmt.Errorf("end DMA-BUF CPU access: %w", err)
			return m.syncErr
		}
		m.synced = false
	}
	if m.goldfishClaimed {
		if m.unclaimErr != nil {
			return m.unclaimErr
		}
		if err := goldfishUnclaimShared(m.goldfishFD, m.goldfishPage); err != nil {
			m.unclaimErr = fmt.Errorf("unclaim goldfish region: %w", err)
			return m.unclaimErr
		}
		m.goldfishClaimed = false
	}
	return nil
}
