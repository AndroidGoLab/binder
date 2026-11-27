//go:build linux

package proxy

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/xaionaro-go/observability"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/tools/pkg/testutil"
)

// withoutWireFeatures drops the feature answerer, which the capability frame
// does not carry: remote features are queried per name instead.
func withoutWireFeatures(caps binder.ProtocolCapabilities) binder.ProtocolCapabilities {
	caps.WireFeatures = nil
	return caps
}

// TestDaemonNegotiatesAndAcceptsLegacyTransactions exercises the real handler.
//
// Example: a client negotiates target facts before an ordinary TCP request.
func TestDaemonNegotiatesAndAcceptsLegacyTransactions(t *testing.T) {
	t.Parallel()
	transport := &versionaware.Transport{}
	d := &Daemon{transport: transport, descriptorCache: map[string]binder.IBinder{"": testutil.NewMockBinder()}}
	server, client := net.Pipe()
	if err := client.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	// Run the daemon peer until the test closes its connection.
	observability.Go(context.Background(), func(ctx context.Context) {
		defer close(done)
		d.handleConnection(ctx, server)
	})
	defer func() { client.Close(); <-done }()
	if err := writeCapabilitiesRequest(client); err != nil {
		t.Fatal(err)
	}
	caps, err := readCapabilitiesResponse(client)
	if err != nil || caps != withoutWireFeatures(transport.ProtocolCapabilities()) {
		t.Fatalf("capabilities %+v: %v", caps, err)
	}
	if err := WriteRequest(client, "", 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	status, reply, err := ReadResponse(client)
	if err != nil || status != 0 || len(reply) == 0 {
		t.Fatalf("legacy transaction status %d reply %x: %v", status, reply, err)
	}
}

// TestDaemonAcceptsOldClient checks that negotiation is not mandatory.
//
// Example: a legacy client can send an empty-descriptor transaction first.
func TestDaemonAcceptsOldClient(t *testing.T) {
	t.Parallel()
	d := &Daemon{transport: &versionaware.Transport{}, descriptorCache: map[string]binder.IBinder{"": testutil.NewMockBinder()}}
	server, client := net.Pipe()
	if err := client.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	// Run the legacy daemon peer until the connection closes.
	observability.Go(context.Background(), func(ctx context.Context) {
		defer close(done)
		d.handleConnection(ctx, server)
	})
	defer func() { client.Close(); <-done }()
	if err := WriteRequest(client, "", 0, 0, nil); err != nil {
		t.Fatal(err)
	}
	status, reply, err := ReadResponse(client)
	if err != nil || status != 0 || len(reply) == 0 {
		t.Fatalf("legacy transaction status %d reply %x: %v", status, reply, err)
	}
}

// TestRemoteTransportNegotiatesBeforeTransactions exercises the TCP constructor.
//
// Example: the endpoint snapshot comes from the daemon, not the host.
func TestRemoteTransportNegotiatesBeforeTransactions(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	transport := &versionaware.Transport{}
	d := &Daemon{transport: transport, descriptorCache: map[string]binder.IBinder{"": testutil.NewMockBinder()}}
	done := make(chan error, 1)
	// Accept one client and serve it with a bounded connection.
	observability.Go(context.Background(), func(ctx context.Context) {
		defer close(done)
		conn, err := listener.Accept()
		if err == nil {
			err = conn.SetDeadline(time.Now().Add(10 * time.Second))
			if err == nil {
				d.handleConnection(ctx, conn)
			} else {
				conn.Close()
			}
		}
		done <- err
	})
	defer func() { listener.Close(); <-done }()
	remote, err := NewRemoteTransport(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	if got := remote.ProtocolCapabilities(); got.WireFeatures == nil || withoutWireFeatures(got) != withoutWireFeatures(transport.ProtocolCapabilities()) {
		t.Fatalf("capabilities %+v", got)
	}
	reply, err := remote.Transact(context.Background(), "", 0, 0, nil)
	if err != nil || reply == nil || reply.TargetAPILevel() != 0 || reply.Len() == 0 {
		t.Fatalf("reply %v: %v", reply, err)
	}
	if err := remote.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestRemoteTransportRejectsLegacyDaemon checks incompatible peer handling.
//
// Example: an old daemon rejects the reserved length instead of guessing an API.
func TestRemoteTransportRejectsLegacyDaemon(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	// Run the legacy request parser as the remote peer.
	observability.Go(context.Background(), func(_ context.Context) {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		if err = conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			done <- err
			return
		}
		_, _, _, _, err = ReadRequest(conn)
		done <- err
	})
	defer func() { listener.Close(); <-done }()
	remote, err := NewRemoteTransport(listener.Addr().String())
	if err == nil || remote != nil {
		t.Fatalf("legacy daemon accepted: remote=%v error=%v", remote, err)
	}
	if err := <-done; err == nil {
		t.Fatal("legacy parser accepted capability marker")
	}
}

// TestRemoteTransportRejectsMalformedNegotiation checks invalid replies.
//
// Example: a peer sending a short response is rejected.
func TestRemoteTransportRejectsMalformedNegotiation(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	// Return an invalid response after receiving a complete negotiation.
	observability.Go(context.Background(), func(_ context.Context) {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		if err = conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			done <- err
			return
		}
		var marker uint32
		if err = binary.Read(conn, binary.BigEndian, &marker); err != nil {
			done <- err
			return
		}
		if marker != capabilitiesMarker {
			done <- fmt.Errorf("unexpected marker %x", marker)
			return
		}
		if err = readCapabilitiesRequest(conn); err != nil {
			done <- err
			return
		}
		done <- WriteResponse(conn, 0, []byte("invalid"))
	})
	defer func() { listener.Close(); <-done }()
	remote, err := NewRemoteTransport(listener.Addr().String())
	if err == nil || remote != nil {
		t.Fatalf("malformed response accepted: remote=%v error=%v", remote, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
