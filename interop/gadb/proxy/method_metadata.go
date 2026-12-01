package proxy

import (
	"encoding/binary"
	"fmt"
	"io"

	"github.com/AndroidGoLab/binder/binder"
)

const (
	// methodQueryMarker identifies a metadata request rather than a Binder transaction.
	//
	// Example: resolve a transaction name before serializing its arguments.
	methodQueryMarker uint32 = 0xfffffffc
	// maxMethodNameBytes limits each descriptor, method name, and parameter descriptor.
	//
	// Example: reject a request before reading an oversized name.
	maxMethodNameBytes = 1024
	// unknownSignature represents an unavailable signature, distinct from zero parameters.
	//
	// Example: native interfaces may supply a known code but no DEX signature.
	unknownSignature uint16 = 0xffff
	// maxMethodParameters bounds metadata independently of the general response size.
	//
	// Example: reject an obviously invalid response parameter count.
	maxMethodParameters = 255
	// maxMethodAnswerBytes bounds a response including its status word.
	//
	// Example: reject a raw-transaction-sized frame on the method channel.
	maxMethodAnswerBytes = 4 + 6 + maxMethodParameters*(2+maxMethodNameBytes)
)

// methodName identifies a transaction method in a target's interface.
//
// Example: look up android.os.IServiceManager's listServices method.
type methodName struct {
	Descriptor binder.Descriptor
	Method     binder.MethodName
}

// valid reports whether both parts can be represented in a metadata request.
//
// Example: reject an empty interface descriptor without sending a frame.
func (n methodName) valid() bool {
	return len(n.Descriptor) > 0 && len(n.Descriptor) <= maxMethodNameBytes && len(n.Method) > 0 && len(n.Method) <= maxMethodNameBytes
}

// methodResolution describes authoritative outcomes of the daemon's resolver.
//
// Example: unknown descriptor alone permits a stable AIDL compiled fallback.
type methodResolution uint32

const (
	// methodResolved means code and optional signature follow.
	//
	// Example: call a method that exists on the target.
	methodResolved methodResolution = iota
	// methodUnknownDescriptor means the target has no table for this interface.
	//
	// Example: a stable HAL may still supply a compiled code.
	methodUnknownDescriptor
	// methodUnknown means the target knows the interface but not this method.
	//
	// Example: reject a method added after the daemon's device build.
	methodUnknown
	// methodRejected means the resolver failed for another reason.
	//
	// Example: do not fall back when a native method requires a specialized codec.
	methodRejected
)

// methodAnswer holds one stable target lookup, including definitive absence.
//
// Example: cache a positive result or missing descriptor for one connection.
type methodAnswer struct {
	Resolution methodResolution
	Metadata   binder.MethodMetadata
	Detail     string
}

// err turns documented resolution outcomes into client errors.
//
// Example: preserve errors.Is(err, binder.ErrUnknownDescriptor) across TCP.
func (a methodAnswer) err(name methodName) error {
	switch a.Resolution {
	case methodResolved:
		return nil
	case methodUnknownDescriptor:
		return fmt.Errorf("remote: %s.%s: %w", name.Descriptor, name.Method, binder.ErrUnknownDescriptor)
	case methodUnknown:
		return fmt.Errorf("remote: %s.%s: %w", name.Descriptor, name.Method, binder.ErrUnknownMethod)
	case methodRejected:
		return binder.MethodResolutionError{Err: fmt.Errorf("remote: resolving %s.%s: %s", name.Descriptor, name.Method, a.Detail)}
	default:
		return fmt.Errorf("unexpected method outcome %d", a.Resolution)
	}
}

// writeMethodQuery sends the marker, two big-endian uint16 lengths, and the names.
//
// Example: request the target's code for listServices.
func writeMethodQuery(
	w io.Writer,
	name methodName,
) error {
	frame := make([]byte, 8, 8+len(name.Descriptor)+len(name.Method))
	binary.BigEndian.PutUint32(frame[:4], methodQueryMarker)
	binary.BigEndian.PutUint16(frame[4:6], uint16(len(name.Descriptor)))
	binary.BigEndian.PutUint16(frame[6:8], uint16(len(name.Method)))
	frame = append(frame, name.Descriptor...)
	frame = append(frame, name.Method...)
	n, err := w.Write(frame)
	if err != nil {
		return err
	}
	if n != len(frame) {
		return io.ErrShortWrite
	}
	return nil
}

// readMethodQuery reads a query after its marker and bounds both names.
//
// Example: reject a truncated descriptor and never ask the resolver about it.
func readMethodQuery(r io.Reader) (methodName, error) {
	var lengths [4]byte
	if _, err := io.ReadFull(r, lengths[:]); err != nil {
		return methodName{}, err
	}
	descriptorLen, methodLen := int(binary.BigEndian.Uint16(lengths[:2])), int(binary.BigEndian.Uint16(lengths[2:]))
	if descriptorLen == 0 || descriptorLen > maxMethodNameBytes || methodLen == 0 || methodLen > maxMethodNameBytes {
		return methodName{}, fmt.Errorf("invalid method query lengths: descriptor=%d method=%d", descriptorLen, methodLen)
	}
	names := make([]byte, descriptorLen+methodLen)
	if _, err := io.ReadFull(r, names); err != nil {
		return methodName{}, err
	}
	return methodName{Descriptor: binder.Descriptor(names[:descriptorLen]), Method: binder.MethodName(names[descriptorLen:])}, nil
}

// writeMethodAnswer serializes a resolution. A success carries a uint32 code,
// uint16 parameter count (ffff if unknown), then length-prefixed descriptors.
// A rejection carries an error message; a definitive absence has no payload.
//
// Example: distinguish a missing signature from a known empty list.
func writeMethodAnswer(
	w io.Writer,
	answer methodAnswer,
) error {
	metadata := answer.Metadata
	switch answer.Resolution {
	case methodResolved:
		if metadata.Code == 0 || len(metadata.Signature) > maxMethodParameters {
			return fmt.Errorf("invalid method metadata code=%d parameters=%d", metadata.Code, len(metadata.Signature))
		}
		payload := binary.BigEndian.AppendUint32(nil, uint32(metadata.Code))
		if metadata.Signature == nil {
			return WriteResponse(w, uint32(methodResolved), binary.BigEndian.AppendUint16(payload, unknownSignature))
		}
		payload = binary.BigEndian.AppendUint16(payload, uint16(len(metadata.Signature)))
		for _, param := range metadata.Signature {
			if len(param) == 0 || len(param) > maxMethodNameBytes {
				return fmt.Errorf("invalid parameter descriptor length %d", len(param))
			}
			payload = binary.BigEndian.AppendUint16(payload, uint16(len(param)))
			payload = append(payload, param...)
		}
		return WriteResponse(w, uint32(methodResolved), payload)
	case methodUnknown, methodUnknownDescriptor:
		return WriteResponse(w, uint32(answer.Resolution), nil)
	case methodRejected:
		detail := answer.Detail
		if len(detail) > maxMethodAnswerBytes-4 {
			detail = detail[:maxMethodAnswerBytes-4]
		}
		return WriteResponse(w, uint32(methodRejected), []byte(detail))
	default:
		return fmt.Errorf("invalid method outcome %d", answer.Resolution)
	}
}

// readMethodAnswer decodes an entire metadata frame and validates its shape.
//
// Example: reject an invalid transaction code or extra signature bytes.
func readMethodAnswer(r io.Reader) (methodAnswer, error) {
	status, payload, err := readResponse(r, maxMethodAnswerBytes)
	if err != nil {
		return methodAnswer{}, err
	}
	result := methodAnswer{Resolution: methodResolution(status)}
	switch result.Resolution {
	case methodUnknown, methodUnknownDescriptor:
		if len(payload) != 0 {
			return methodAnswer{}, fmt.Errorf("unexpected payload for missing method outcome %d", status)
		}
	case methodRejected:
		if len(payload) == 0 {
			return methodAnswer{}, fmt.Errorf("missing method rejection detail")
		}
		result.Detail = string(payload)
	case methodResolved:
		metadata, err := decodeMethodMetadata(payload)
		if err != nil {
			return methodAnswer{}, err
		}
		result.Metadata = metadata
	default:
		return methodAnswer{}, fmt.Errorf("unknown method outcome %d", status)
	}
	return result, nil
}

// decodeMethodMetadata validates the code, parameter count, and descriptor boundaries.
//
// Example: a zero count yields a known empty signature, not nil.
func decodeMethodMetadata(data []byte) (binder.MethodMetadata, error) {
	if len(data) < 6 {
		return binder.MethodMetadata{}, fmt.Errorf("short resolved method metadata")
	}
	code := binder.TransactionCode(binary.BigEndian.Uint32(data[:4]))
	if code == 0 {
		return binder.MethodMetadata{}, fmt.Errorf("resolved method has no transaction code")
	}
	count := binary.BigEndian.Uint16(data[4:6])
	data = data[6:]
	metadata := binder.MethodMetadata{Code: code}
	if count == unknownSignature && len(data) == 0 {
		return metadata, nil
	}
	if count > maxMethodParameters || int(count) > len(data)/3 {
		return binder.MethodMetadata{}, fmt.Errorf("invalid method parameter count %d", count)
	}
	metadata.Signature = make([]string, count)
	for i := range metadata.Signature {
		if len(data) < 2 {
			return binder.MethodMetadata{}, fmt.Errorf("missing method parameter length")
		}
		length := int(binary.BigEndian.Uint16(data[:2]))
		data = data[2:]
		if length == 0 || length > maxMethodNameBytes || length > len(data) {
			return binder.MethodMetadata{}, fmt.Errorf("invalid method parameter length %d", length)
		}
		metadata.Signature[i] = string(data[:length])
		data = data[length:]
	}
	if len(data) != 0 {
		return binder.MethodMetadata{}, fmt.Errorf("unexpected method signature trailer")
	}
	return metadata, nil
}
