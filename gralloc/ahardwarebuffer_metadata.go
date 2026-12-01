package gralloc

import (
	"encoding/binary"
	"errors"
)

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
