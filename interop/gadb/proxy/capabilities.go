package proxy

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// writeCapabilitiesRequest sends the fixed control request.
//
// Example: negotiate before sending any Binder transactions.
func writeCapabilitiesRequest(w io.Writer) error {
	var request [16]byte
	binary.BigEndian.PutUint32(request[0:4], capabilitiesMarker)
	binary.BigEndian.PutUint32(request[4:8], capabilitiesRequestLen)
	copy(request[8:12], capabilitiesMagic)
	binary.BigEndian.PutUint32(request[12:16], capabilitiesVersion)
	n, err := w.Write(request[:])
	if err != nil {
		return err
	}
	if n != len(request) {
		return io.ErrShortWrite
	}
	return nil
}

// readCapabilitiesRequest validates a control request following its marker.
//
// Example: reject an unknown control protocol before allocating a body.
func readCapabilitiesRequest(r io.Reader) error {
	var request [12]byte
	if _, err := io.ReadFull(r, request[:4]); err != nil {
		return fmt.Errorf("reading capability request length: %w", err)
	}
	if n := binary.BigEndian.Uint32(request[:4]); n != capabilitiesRequestLen {
		return fmt.Errorf("invalid capability request length %d", n)
	}
	if _, err := io.ReadFull(r, request[4:]); err != nil {
		return fmt.Errorf("reading capability request: %w", err)
	}
	if string(request[4:8]) != capabilitiesMagic || binary.BigEndian.Uint32(request[8:]) != capabilitiesVersion {
		return fmt.Errorf("unsupported capability request")
	}
	return nil
}

// writeCapabilitiesResponse sends the target snapshot using a response frame.
//
// Example: return the daemon's connection capabilities to a client.
func writeCapabilitiesResponse(
	w io.Writer,
	caps binder.ProtocolCapabilities,
) error {
	if caps.APILevel < 0 || uint64(caps.APILevel) > math.MaxInt32 || caps.DisplayInfoWireProfile > parcel.DisplayInfoWireProfileAndroid14Vsync || caps.SurfaceComposerCapture > binder.SurfaceComposerCaptureAndroid14R35 {
		return fmt.Errorf("invalid target capabilities: %+v", caps)
	}
	var data [capabilitiesResponseLen]byte
	copy(data[:4], capabilitiesMagic)
	binary.BigEndian.PutUint32(data[4:8], capabilitiesVersion)
	binary.BigEndian.PutUint32(data[8:12], uint32(caps.APILevel))
	binary.BigEndian.PutUint32(data[12:16], uint32(caps.DisplayInfoWireProfile))
	binary.BigEndian.PutUint32(data[16:20], uint32(caps.SurfaceComposerCapture))
	return WriteResponse(w, 0, data[:])
}

// readCapabilitiesResponse validates and decodes the fixed response frame.
//
// Example: reject a malformed or incompatible daemon before publishing a client.
func readCapabilitiesResponse(r io.Reader) (binder.ProtocolCapabilities, error) {
	var frame [8 + capabilitiesResponseLen]byte
	if _, err := io.ReadFull(r, frame[:4]); err != nil {
		return binder.ProtocolCapabilities{}, fmt.Errorf("reading capability response length: %w", err)
	}
	if n := binary.BigEndian.Uint32(frame[:4]); n != 4+capabilitiesResponseLen {
		return binder.ProtocolCapabilities{}, fmt.Errorf("invalid capability response length %d", n)
	}
	if _, err := io.ReadFull(r, frame[4:]); err != nil {
		return binder.ProtocolCapabilities{}, fmt.Errorf("reading capability response: %w", err)
	}
	if status := binary.BigEndian.Uint32(frame[4:8]); status != 0 {
		return binder.ProtocolCapabilities{}, fmt.Errorf("capability response status %d", status)
	}
	if string(frame[8:12]) != capabilitiesMagic || binary.BigEndian.Uint32(frame[12:16]) != capabilitiesVersion {
		return binder.ProtocolCapabilities{}, fmt.Errorf("unsupported capability response")
	}
	api := binary.BigEndian.Uint32(frame[16:20])
	profile := binary.BigEndian.Uint32(frame[20:24])
	capture := binary.BigEndian.Uint32(frame[24:28])
	if api > math.MaxInt32 || profile > uint32(parcel.DisplayInfoWireProfileAndroid14Vsync) || capture > uint32(binder.SurfaceComposerCaptureAndroid14R35) {
		return binder.ProtocolCapabilities{}, fmt.Errorf("invalid capability values: api=%d display=%d capture=%d", api, profile, capture)
	}
	// TODO: carry the device's wire features (aconfig flags, dex fields) as
	// WireFeatures; without them host-side marshalling of feature-gated
	// parcelables (Intent) reports the feature unknown.
	return binder.ProtocolCapabilities{
		APILevel:                int(api),
		DisplayInfoWireProfile:  parcel.DisplayInfoWireProfile(profile),
		SurfaceComposerCapture: binder.SurfaceComposerCapture(capture),
	}, nil
}
