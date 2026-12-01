//go:build android && arm && cgo && binder_ahb_ndk

package gralloc

import (
	"errors"
	"fmt"
	"io"

	"golang.org/x/sys/unix"
)

const (
	// ahbImportMaxBytes is the packet buffer size in Android 10's public socket importer.
	//
	// Example: reject a packet that the compatibility target would truncate.
	ahbImportMaxBytes = 4096 * 4
	// ahbImportMaxFDs is the SCM_RIGHTS capacity in Android 10's public socket importer.
	//
	// Example: do not hand the NDK a descriptor packet beyond its receive capacity.
	ahbImportMaxFDs = 128
)

// importAHB sends the flattened GraphicBuffer through the public native socket path.
// The socket carries distinct descriptor references, leaving the Go-owned FDs in place.
//
// Example: import a structured capture on Android ARM without private VNDK symbols.
func importAHB(
	want ahbMetadata,
	raw []byte,
	fds []int32,
) (handle ahbHandle, result error) {
	if len(raw) > ahbImportMaxBytes || len(fds) > ahbImportMaxFDs {
		return ahbHandle{}, errors.New("AHardwareBuffer import exceeds native socket capacity")
	}
	var rights [ahbImportMaxFDs]int
	for i, fd := range fds {
		rights[i] = int(fd)
	}

	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return ahbHandle{}, fmt.Errorf("create AHardwareBuffer import socket: %w", err)
	}
	defer // Close the socket pair and any imported reference on error.
	//
	// Example: discard a native import whose dimensions disagree with the wire metadata.
	func() {
		result = errors.Join(result, closeAHBSockets(pair))
		if result != nil && handle.ptr != nil {
			result = errors.Join(result, handle.release())
		}
	}()

	n, err := unix.SendmsgN(pair[0], raw, unix.UnixRights(rights[:len(fds)]...), nil, unix.MSG_NOSIGNAL)
	if err != nil {
		return ahbHandle{}, fmt.Errorf("send AHardwareBuffer import: %w", err)
	}
	if n != len(raw) {
		return ahbHandle{}, fmt.Errorf("send AHardwareBuffer import: %w", io.ErrShortWrite)
	}

	handle, err = receiveAHB(pair[1])
	if err != nil {
		return ahbHandle{}, err
	}
	got, err := handle.describe()
	if err != nil {
		return handle, err
	}
	if got != want {
		return handle, fmt.Errorf("native AHardwareBuffer import description %+v disagrees with flattened metadata %+v", got, want)
	}
	return handle, nil
}
