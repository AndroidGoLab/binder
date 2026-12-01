package gralloc

import (
	"encoding/binary"
	"errors"
	"fmt"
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

// clonedAHB describes the ownership operations on an acquired native reference.
//
// Example: validate a clone before the buffer owner takes responsibility for it.
type clonedAHB interface {
	// describe reports the geometry and usage assigned by the native mapper.
	//
	// Example: compare the imported stride with the original metadata.
	describe() (ahbMetadata, error)
	// release discards the native reference on a failed local validation.
	//
	// Example: return a clone whose stride does not match the wire metadata.
	release() error
}

// validateClonedAHB checks the imported description and releases on failure.
//
// Example: retain caller ownership of the original descriptor on mapper mismatch.
func validateClonedAHB(
	h clonedAHB,
	want ahbMetadata,
) error {
	got, err := h.describe()
	if err != nil {
		return errors.Join(err, h.release())
	}
	if got != want {
		return errors.Join(fmt.Errorf("native AHardwareBuffer import description %+v disagrees with flattened metadata %+v", got, want), h.release())
	}
	return nil
}

// ahbMetadataHeaderSize is the flattened header size preceding handle integers.
//
// Example: calculate the first opaque allocator word's byte offset.
const ahbMetadataHeaderSize = 52

// ahbMetadata describes the expected native buffer geometry and usage.
//
// Example: validate socket metadata against AHardwareBuffer_describe.
type ahbMetadata struct {
	width, height, layers, format, stride uint32
	usage                                 uint64
}

// validateAHBMetadata checks the flattened header and extracts opaque integers.
//
// Example: reject a transport whose descriptor count disagrees with the header.
func validateAHBMetadata(
	raw []byte,
	d ahbMetadata,
	fdCount int,
) ([]int32, error) {
	got, err := decodeAHBMetadata(raw, fdCount)
	if err != nil {
		return nil, err
	}
	if got != d {
		return nil, errors.New("AHardwareBuffer flattened metadata disagrees with native description")
	}
	ints := make([]int32, (len(raw)-ahbMetadataHeaderSize)/4)
	for i := range ints {
		ints[i] = int32(binary.LittleEndian.Uint32(raw[ahbMetadataHeaderSize+i*4:]))
	}
	return ints, nil
}

// decodeAHBMetadata validates the flattened wire envelope without copying its opaque words.
//
// Example: import a received buffer using its original metadata and owned descriptors.
func decodeAHBMetadata(
	raw []byte,
	fdCount int,
) (ahbMetadata, error) {
	if len(raw) < ahbMetadataHeaderSize {
		return ahbMetadata{}, errors.New("short AHardwareBuffer metadata")
	}
	u := binary.LittleEndian.Uint32
	if u(raw) != graphicBufferMagic || uint64(u(raw[40:])) != uint64(fdCount) ||
		uint64(u(raw[44:]))*4 != uint64(len(raw)-ahbMetadataHeaderSize) {
		return ahbMetadata{}, errors.New("invalid AHardwareBuffer flattened metadata")
	}
	return ahbMetadata{
		width: u(raw[4:]), height: u(raw[8:]), stride: u(raw[12:]), format: u(raw[16:]),
		layers: u(raw[20:]), usage: uint64(u(raw[24:])) | uint64(u(raw[48:]))<<32,
	}, nil
}

// ahbCloneWords assembles a temporary native_handle_t borrowing the originals.
//
// Example: pass a scoped handle to the clone method while Go retains every FD.
func ahbCloneWords(
	raw []byte,
	fds []int32,
) []int32 {
	intCount := (len(raw) - ahbMetadataHeaderSize) / 4
	handle := make([]int32, 3+len(fds)+intCount)
	handle[0], handle[1], handle[2] = nativeHandleHeaderBytes, int32(len(fds)), int32(intCount)
	copy(handle[3:], fds)
	for i := range intCount {
		handle[3+len(fds)+i] = int32(binary.LittleEndian.Uint32(raw[ahbMetadataHeaderSize+i*4:]))
	}
	return handle
}
