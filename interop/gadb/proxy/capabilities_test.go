package proxy

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// TestCapabilitiesFraming checks the fixed negotiation frames and invalid values.
//
// Example: a remote connection receives the daemon's target rather than the host API.
func TestCapabilitiesFraming(t *testing.T) {
	t.Parallel()
	var request bytes.Buffer
	if err := writeCapabilitiesRequest(&request); err != nil { t.Fatal(err) }
	if got := binary.BigEndian.Uint32(request.Next(4)); got != capabilitiesMarker { t.Fatalf("marker %x", got) }
	if err := readCapabilitiesRequest(&request); err != nil { t.Fatal(err) }
	var malformed bytes.Buffer
	if err := writeCapabilitiesRequest(&malformed); err != nil {
		t.Fatal(err)
	}
	body := append([]byte(nil), malformed.Bytes()[4:]...)
	for _, offset := range []int{0, 4, 8} {
		bad := append([]byte(nil), body...)
		binary.BigEndian.PutUint32(bad[offset:offset+4], ^uint32(0))
		if err := readCapabilitiesRequest(bytes.NewReader(bad)); err == nil {
			t.Fatalf("accepted malformed request field at %d", offset)
		}
	}
	for n := range len(body) {
		if err := readCapabilitiesRequest(bytes.NewReader(body[:n])); err == nil {
			t.Fatalf("accepted truncated request of length %d", n)
		}
	}
	want := binder.ProtocolCapabilities{
		APILevel: 37, DisplayInfoWireProfile: parcel.DisplayInfoWireProfileAndroid14Initial,
		SurfaceComposerCapture: binder.SurfaceComposerCaptureStructuredWithBlur,
	}
	var unknown bytes.Buffer
	if err := writeCapabilitiesResponse(&unknown, binder.ProtocolCapabilities{}); err != nil {
		t.Fatal(err)
	}
	if got, err := readCapabilitiesResponse(&unknown); err != nil || got != (binder.ProtocolCapabilities{}) {
		t.Fatalf("unknown capabilities: %+v, error %v", got, err)
	}
	var response bytes.Buffer
	if err := writeCapabilitiesResponse(&response, want); err != nil { t.Fatal(err) }
	encoded := append([]byte(nil), response.Bytes()...)
	got, err := readCapabilitiesResponse(&response)
	if err != nil || got != want { t.Fatalf("got %+v, error %v", got, err) }
	for _, offset := range []int{0, 4, 8, 12, 16, 20, 24} {
		bad := append([]byte(nil), encoded...)
		binary.BigEndian.PutUint32(bad[offset:offset+4], ^uint32(0))
		if _, err := readCapabilitiesResponse(bytes.NewReader(bad)); err == nil { t.Fatalf("accepted malformed field at %d", offset) }
	}
	for n := range len(encoded) {
		if _, err := readCapabilitiesResponse(bytes.NewReader(encoded[:n])); err == nil { t.Fatalf("accepted truncated frame of length %d", n) }
	}
}

// TestLegacyRequestDoesNotCollide checks legal legacy requests and control frames.
//
// Example: an old client can send an empty descriptor and zero code.
func TestLegacyRequestDoesNotCollide(t *testing.T) {
	t.Parallel()
	var frame bytes.Buffer
	if err := WriteRequest(&frame, "", 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	descriptor, code, flags, data, err := ReadRequest(&frame)
	if err != nil || descriptor != "" || code != 0 || flags != 0 || len(data) != 0 {
		t.Fatalf("legacy request %q %d %d %x: %v", descriptor, code, flags, data, err)
	}
	var request bytes.Buffer
	if err := writeCapabilitiesRequest(&request); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := ReadRequest(&request); err == nil {
		t.Fatal("legacy parser accepted the reserved capability marker")
	}
}
