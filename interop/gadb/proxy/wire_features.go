package proxy

import (
	"encoding/binary"
	"fmt"
	"io"
	"time"

	"github.com/AndroidGoLab/binder/parcel"
)

// A wire feature query asks the daemon to evaluate one parcel.WireFeatures
// name on the device, after capability negotiation:
//
//	request:  [uint32 wireFeatureQueryMarker][uint32 name_len][name]
//	response: [uint32 total_len=5][uint32 status=0][uint8 wireFeatureState]
//
// Device answers are build-time facts, so the host caches each one.
const (
	// wireFeatureQueryMarker cannot be a legal request length (above maxMessageLen).
	wireFeatureQueryMarker uint32 = 0xfffffffe
	// maxWireFeatureNameLen bounds a queried feature name.
	maxWireFeatureNameLen = 1024
)

// wireFeatureState is the daemon's answer for one feature.
//
// Example: wireFeatureEnabled for an enabled read-only aconfig flag.
type wireFeatureState uint8

const (
	// wireFeatureUnknown means the device cannot tell.
	wireFeatureUnknown wireFeatureState = iota
	// wireFeatureDisabled means the feature is known to be off.
	wireFeatureDisabled
	// wireFeatureEnabled means the feature is known to be on.
	wireFeatureEnabled
)

// newWireFeatureState encodes a Feature answer.
//
// Example: newWireFeatureState(true, true) is wireFeatureEnabled.
func newWireFeatureState(enabled, known bool) wireFeatureState {
	switch {
	case !known:
		return wireFeatureUnknown
	case enabled:
		return wireFeatureEnabled
	default:
		return wireFeatureDisabled
	}
}

// answer decodes the state back into a Feature answer.
//
// Example: enabled, known := wireFeatureEnabled.answer().
func (s wireFeatureState) answer() (enabled, known bool) {
	return s == wireFeatureEnabled, s != wireFeatureUnknown
}

// writeWireFeatureQuery sends one feature query frame.
//
// Example: writeWireFeatureQuery(conn, "aconfig:android.security.prevent_intent_redirect").
func writeWireFeatureQuery(
	w io.Writer,
	name string,
) error {
	if name == "" || len(name) > maxWireFeatureNameLen {
		return fmt.Errorf("invalid wire feature name length %d", len(name))
	}
	frame := make([]byte, 8+len(name))
	binary.BigEndian.PutUint32(frame[0:4], wireFeatureQueryMarker)
	binary.BigEndian.PutUint32(frame[4:8], uint32(len(name)))
	copy(frame[8:], name)
	n, err := w.Write(frame)
	if err != nil {
		return fmt.Errorf("writing wire feature query: %w", err)
	}
	if n != len(frame) {
		return fmt.Errorf("writing wire feature query: %w", io.ErrShortWrite)
	}
	return nil
}

// readWireFeatureQuery reads a query's name after its marker.
//
// Example: the daemon reads the name, then answers it.
func readWireFeatureQuery(r io.Reader) (string, error) {
	var length uint32
	if err := binary.Read(r, binary.BigEndian, &length); err != nil {
		return "", fmt.Errorf("reading wire feature name length: %w", err)
	}
	if length == 0 || length > maxWireFeatureNameLen {
		return "", fmt.Errorf("invalid wire feature name length %d", length)
	}
	name := make([]byte, length)
	if _, err := io.ReadFull(r, name); err != nil {
		return "", fmt.Errorf("reading wire feature name: %w", err)
	}
	return string(name), nil
}

// writeWireFeatureAnswer evaluates name with the daemon's features and sends
// the answer; nil features answer unknown.
//
// Example: writeWireFeatureAnswer(conn, caps.WireFeatures, name).
func writeWireFeatureAnswer(
	w io.Writer,
	features parcel.WireFeatures,
	name string,
) error {
	state := wireFeatureUnknown
	if features != nil {
		state = newWireFeatureState(features.Feature(name))
	}
	return WriteResponse(w, 0, []byte{byte(state)})
}

// readWireFeatureAnswer reads and validates one answer frame.
//
// Example: state, err := readWireFeatureAnswer(conn).
func readWireFeatureAnswer(r io.Reader) (wireFeatureState, error) {
	status, data, err := readResponse(r, 5)
	if err != nil {
		return wireFeatureUnknown, err
	}
	if status != 0 || len(data) != 1 || wireFeatureState(data[0]) > wireFeatureEnabled {
		return wireFeatureUnknown, fmt.Errorf("invalid wire feature answer: status %d, payload %x", status, data)
	}
	return wireFeatureState(data[0]), nil
}

// remoteWireFeatures answers features by asking the daemon over the
// transport's connection, caching each device answer.
//
// Example: a host-side proxy marshals an Intent gated on the device's flags.
type remoteWireFeatures struct {
	transport *RemoteTransport
}

var _ parcel.WireFeatures = remoteWireFeatures{}

// Feature asks the daemon once per name; a failed exchange is unknown and
// is not cached, so a feature-gated codec reports the name.
//
// Example: enabled, known := features.Feature("dexfield:android.content.Intent.mExtendedFlags").
func (f remoteWireFeatures) Feature(name string) (enabled, known bool) {
	rt := f.transport
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.retired != nil || name == "" || len(name) > maxWireFeatureNameLen {
		return false, false
	}

	if state, ok := rt.featureAnswers[name]; ok {
		return state.answer()
	}
	if err := rt.conn.SetDeadline(time.Now().Add(methodMetadataTimeout)); err != nil {
		rt.recordStreamFailure(err)
		return false, false
	}
	if err := writeWireFeatureQuery(rt.conn, name); err != nil {
		rt.recordStreamFailure(err)
		return false, false
	}
	state, err := readWireFeatureAnswer(rt.conn)
	if err != nil {
		rt.recordStreamFailure(err)
		return false, false
	}
	if err := rt.conn.SetDeadline(time.Time{}); err != nil {
		rt.recordStreamFailure(err)
		return false, false
	}
	rt.featureAnswers[name] = state
	return state.answer()
}
