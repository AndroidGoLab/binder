package proxy

import (
	"encoding/binary"
	"fmt"
	"io"
)

// Wire protocol for TCP transport between the host-side proxy and the
// device-side daemon.
//
// Request format:
//   [uint32 total_len][uint32 descriptor_len][descriptor_bytes][uint32 code][uint32 flags][parcel_data]
//
// Response format:
//   [uint32 total_len][uint32 status_code][reply_parcel_data]
//
// All integers are big-endian.

const (
	// maxMessageLen caps the maximum wire message to prevent
	// unbounded allocations from corrupted or malicious frames.
	maxMessageLen = 16 * 1024 * 1024 // 16 MiB
	// capabilitiesMarker cannot be a legal legacy request length.
	capabilitiesMarker uint32 = 0xffffffff
	// capabilitiesVersion separately negotiates device method metadata and service discovery.
	//
	// Example: negotiate semantic service discovery before issuing a presence query.
	capabilitiesVersion uint32 = 4
	// capabilitiesRequestLen is the exact control request body size.
	capabilitiesRequestLen = 8
	// capabilitiesResponseLen is the exact control response payload size.
	capabilitiesResponseLen = 20
	// capabilitiesMagic identifies the capability negotiation protocol.
	capabilitiesMagic = "BCP1"
	// rawRequestHeaderBytes counts the descriptor length, code, and flags.
	//
	// Example: subtract the fixed fields before validating the descriptor extent.
	rawRequestHeaderBytes = 12
)

// requestBodyLength checks the extent before encoding and returns its wire size.
//
// Example: admit an API29 request using the sum of its projected byte spans.
func requestBodyLength(
	descriptor string,
	dataLen int,
) (int, error) {
	if len(descriptor) > maxMessageLen-rawRequestHeaderBytes || dataLen > maxMessageLen-rawRequestHeaderBytes-len(descriptor) {
		return 0, fmt.Errorf("transaction request exceeds %d bytes", maxMessageLen)
	}
	return rawRequestHeaderBytes + len(descriptor) + dataLen, nil
}

// WriteRequest serializes a transaction request onto w.
//
// Example: send opaque numeric data without applying interface-token conversion.
func WriteRequest(
	w io.Writer,
	descriptor string,
	code uint32,
	flags uint32,
	data []byte,
) error {
	totalLen, err := requestBodyLength(descriptor, len(data))
	if err != nil {
		return err
	}
	return writeRequest(w, descriptor, code, flags, totalLen, data, nil)
}

// writeRequest assembles an admitted frame directly from the supplied data spans.
//
// Example: omit the modern vendor header without copying the Parcel first.
func writeRequest(
	w io.Writer,
	descriptor string,
	code uint32,
	flags uint32,
	totalLen int,
	first []byte,
	second []byte,
) error {
	buf := make([]byte, 4+totalLen)
	binary.BigEndian.PutUint32(buf[0:4], uint32(totalLen))
	off := 4
	binary.BigEndian.PutUint32(buf[off:off+4], uint32(len(descriptor)))
	off += 4
	copy(buf[off:off+len(descriptor)], descriptor)
	off += len(descriptor)
	binary.BigEndian.PutUint32(buf[off:off+4], code)
	off += 4
	binary.BigEndian.PutUint32(buf[off:off+4], flags)
	off += 4
	off += copy(buf[off:], first)
	copy(buf[off:], second)

	n, err := w.Write(buf)
	if err != nil {
		return fmt.Errorf("writing request: %w", err)
	}
	if n != len(buf) {
		return fmt.Errorf("writing request: %w", io.ErrShortWrite)
	}
	return nil
}

// ReadRequest deserializes a transaction request from r.
//
// Example: read one request and leave the next frame in the stream.
func ReadRequest(
	r io.Reader,
) (descriptor string, code uint32, flags uint32, data []byte, err error) {
	var totalLen uint32
	if err = binary.Read(r, binary.BigEndian, &totalLen); err != nil {
		return "", 0, 0, nil, fmt.Errorf("reading request total_len: %w", err)
	}
	return readRequestBody(r, totalLen)
}

// readRequestBody parses a legacy request after its length has been read.
//
// Example: the daemon dispatches the reserved marker before parsing a request.
func readRequestBody(
	r io.Reader,
	totalLen uint32,
) (descriptor string, code uint32, flags uint32, data []byte, err error) {
	if totalLen > maxMessageLen {
		return "", 0, 0, nil, fmt.Errorf("request too large: %d bytes (max %d)", totalLen, maxMessageLen)
	}
	if totalLen < rawRequestHeaderBytes {
		return "", 0, 0, nil, fmt.Errorf("request payload too short for fixed fields")
	}

	payload := make([]byte, totalLen)
	if _, err = io.ReadFull(r, payload); err != nil {
		return "", 0, 0, nil, fmt.Errorf("reading request payload: %w", err)
	}

	descLen := binary.BigEndian.Uint32(payload[0:4])
	off := uint32(4)

	if descLen > totalLen-rawRequestHeaderBytes {
		return "", 0, 0, nil, fmt.Errorf("descriptor length %d exceeds request descriptor and data extent", descLen)
	}
	descriptor = string(payload[off : off+descLen])
	off += descLen

	code = binary.BigEndian.Uint32(payload[off : off+4])
	off += 4
	flags = binary.BigEndian.Uint32(payload[off : off+4])
	off += 4

	data = payload[off:]
	return descriptor, code, flags, data, nil
}

// WriteResponse serializes a transaction response onto w.
func WriteResponse(
	w io.Writer,
	statusCode uint32,
	data []byte,
) error {
	if len(data) > maxMessageLen-4 {
		return fmt.Errorf("transaction response exceeds %d bytes", maxMessageLen)
	}
	// total_len covers: status_code(4) + data
	totalLen := 4 + len(data)

	buf := make([]byte, 4+totalLen)
	binary.BigEndian.PutUint32(buf[0:4], uint32(totalLen))
	binary.BigEndian.PutUint32(buf[4:8], statusCode)
	copy(buf[8:], data)

	n, err := w.Write(buf)
	if err != nil {
		return fmt.Errorf("writing response: %w", err)
	}
	if n != len(buf) {
		return fmt.Errorf("writing response: %w", io.ErrShortWrite)
	}
	return nil
}

// ReadResponse deserializes a transaction response from r.
func ReadResponse(
	r io.Reader,
) (statusCode uint32, data []byte, err error) {
	return readResponse(r, maxMessageLen)
}

// readResponse reads one response bounded by the operation's frame contract.
//
// Example: metadata frames cannot allocate the full raw transaction limit.
func readResponse(
	r io.Reader,
	maxLength uint32,
) (statusCode uint32, data []byte, err error) {
	var totalLen uint32
	if err = binary.Read(r, binary.BigEndian, &totalLen); err != nil {
		return 0, nil, fmt.Errorf("reading response total_len: %w", err)
	}
	if totalLen > maxLength {
		return 0, nil, fmt.Errorf("response too large: %d bytes (max %d)", totalLen, maxLength)
	}
	if totalLen < 4 {
		return 0, nil, fmt.Errorf("response payload too short for status_code")
	}

	payload := make([]byte, totalLen)
	if _, err = io.ReadFull(r, payload); err != nil {
		return 0, nil, fmt.Errorf("reading response payload: %w", err)
	}

	statusCode = binary.BigEndian.Uint32(payload[0:4])
	data = payload[4:]
	return statusCode, data, nil
}
