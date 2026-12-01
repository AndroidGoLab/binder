package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/xaionaro-go/observability"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/parcel"
)

const (
	creatorTokenGate  = "aconfig:android.security.prevent_intent_redirect"
	extendedFlagsGate = "dexfield:android.content.Intent.mExtendedFlags"
)

// deviceAnswers stands for the device's evaluated features; absent is unknown.
type deviceAnswers map[string]bool

func (d deviceAnswers) Feature(name string) (bool, bool) {
	v, ok := d[name]
	return v, ok
}

// remoteOver returns a RemoteTransport on one end of a pipe whose other end
// answers wire feature queries like the daemon, from answers, counting them.
func remoteOver(t *testing.T, answers deviceAnswers) (*RemoteTransport, *int) {
	t.Helper()
	server, client := net.Pipe()
	if err := client.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	queries := new(int)
	done := make(chan struct{})
	// Serve wire feature queries the way Daemon.serveConnection does after negotiation.
	observability.Go(context.Background(), func(ctx context.Context) {
		defer close(done)
		for {
			var marker [4]byte
			if _, err := io.ReadFull(server, marker[:]); err != nil {
				return
			}
			name, err := readWireFeatureQuery(server)
			if err != nil {
				return
			}
			*queries++
			if err := writeWireFeatureAnswer(server, answers, name); err != nil {
				return
			}
		}
	})
	t.Cleanup(func() { client.Close(); server.Close(); <-done })
	rt := &RemoteTransport{conn: client, featureAnswers: make(map[string]wireFeatureState)}
	rt.capabilities.WireFeatures = remoteWireFeatures{transport: rt}
	return rt, queries
}

// TestRemoteIntentMarshalUsesDeviceFeatures marshals an Intent on the host
// with the remote device's answers: each gate answered true writes its
// field, answered false omits it, and an unknown gate fails naming it.
func TestRemoteIntentMarshalUsesDeviceFeatures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	intent := &content.Intent{Action: "com.example.ACTION", ExtendedFlags: 7}
	marshal := func(answers deviceAnswers) ([]byte, error) {
		rt, _ := remoteOver(t, answers)
		p := parcel.New()
		p.SetWireFeatures(rt.ProtocolCapabilities().WireFeatures)
		err := intent.MarshalParcel(ctx, p)
		return p.Data(), err
	}

	both, err := marshal(deviceAnswers{creatorTokenGate: true, extendedFlagsGate: true})
	if err != nil {
		t.Fatal(err)
	}
	neither, err := marshal(deviceAnswers{creatorTokenGate: false, extendedFlagsGate: false})
	if err != nil {
		t.Fatal(err)
	}
	// One int32 each: mExtendedFlags and the null creator-token marker.
	if len(both) != len(neither)+8 {
		t.Fatalf("gates on: %d bytes, off: %d bytes; want 8 more when on", len(both), len(neither))
	}
	if !bytes.Contains(both, []byte{7, 0, 0, 0}) || !bytes.HasSuffix(both, []byte{0, 0, 0, 0}) {
		t.Fatalf("gates on: wire %x lacks mExtendedFlags or the creator-token tail", both)
	}

	for _, unknown := range []string{creatorTokenGate, extendedFlagsGate} {
		answers := deviceAnswers{creatorTokenGate: true, extendedFlagsGate: true}
		delete(answers, unknown)
		if _, err := marshal(answers); err == nil || !strings.Contains(err.Error(), unknown) {
			t.Fatalf("device cannot tell %s: err %v, want one naming it", unknown, err)
		}
	}
}

// TestRemoteWireFeaturesCacheAnswers checks one query per name, and that a
// broken connection is unknown rather than a guess.
func TestRemoteWireFeaturesCacheAnswers(t *testing.T) {
	t.Parallel()
	rt, queries := remoteOver(t, deviceAnswers{creatorTokenGate: true})
	features := rt.ProtocolCapabilities().WireFeatures
	for range 3 {
		if enabled, known := features.Feature(creatorTokenGate); !enabled || !known {
			t.Fatalf("Feature = (%v, %v), want enabled and known", enabled, known)
		}
	}
	if *queries != 1 {
		t.Fatalf("%d queries for one name, want 1", *queries)
	}
	if err := rt.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if enabled, known := features.Feature(extendedFlagsGate); enabled || known {
		t.Fatalf("closed connection: Feature = (%v, %v), want unknown", enabled, known)
	}
}

// TestWireFeatureFraming checks the query and answer frames reject bad input.
func TestWireFeatureFraming(t *testing.T) {
	t.Parallel()
	if err := writeWireFeatureQuery(new(bytes.Buffer), ""); err == nil {
		t.Fatal("empty name accepted")
	}
	var frame bytes.Buffer
	if err := writeWireFeatureQuery(&frame, creatorTokenGate); err != nil {
		t.Fatal(err)
	}
	encoded := frame.Bytes()[4:]
	if name, err := readWireFeatureQuery(bytes.NewReader(encoded)); err != nil || name != creatorTokenGate {
		t.Fatalf("query round trip: %q, %v", name, err)
	}
	for n := range len(encoded) {
		if _, err := readWireFeatureQuery(bytes.NewReader(encoded[:n])); err == nil {
			t.Fatalf("truncated query of length %d accepted", n)
		}
	}
	var bad bytes.Buffer
	if err := WriteResponse(&bad, 0, []byte{3}); err != nil {
		t.Fatal(err)
	}
	if _, err := readWireFeatureAnswer(&bad); err == nil {
		t.Fatal("out-of-range answer accepted")
	}
	var unknown bytes.Buffer
	if err := writeWireFeatureAnswer(&unknown, nil, creatorTokenGate); err != nil {
		t.Fatal(err)
	}
	if state, err := readWireFeatureAnswer(&unknown); err != nil || state != wireFeatureUnknown {
		t.Fatalf("daemon without features: %v, %v; want unknown", state, err)
	}
}

type featureDeadlineFailure struct {
	net.Conn
	deadlineErr error
	closeErr    error
}

func (c featureDeadlineFailure) SetDeadline(time.Time) error { return c.deadlineErr }

func (c featureDeadlineFailure) Close() error { return c.closeErr }

func TestWireFeatureFailureRetainsStreamCause(t *testing.T) {
	deadlineErr := errors.New("setting feature deadline")
	closeErr := errors.New("closing failed feature connection")
	rt := &RemoteTransport{conn: featureDeadlineFailure{deadlineErr: deadlineErr, closeErr: closeErr}}
	if enabled, known := (remoteWireFeatures{transport: rt}).Feature(creatorTokenGate); enabled || known {
		t.Fatal("failed feature exchange returned a known answer")
	}
	_, err := rt.Transact(t.Context(), "test.IService", 1, 0, nil)
	if !errors.Is(err, deadlineErr) || !errors.Is(err, closeErr) {
		t.Fatalf("later operation lost the original stream errors: %v", err)
	}
}
