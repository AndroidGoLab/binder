package proxy

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
	"github.com/stretchr/testify/require"
)

func TestMethodMetadataDistinguishesAbsenceAndEmptySignature(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		status  uint32
		payload []byte
		want    binder.MethodMetadata
		wantErr error
	}{
		{name: "unknown signature", payload: []byte{0, 0, 0, 27, 0xff, 0xff}, want: binder.MethodMetadata{Code: 27}},
		{name: "known empty signature", payload: []byte{0, 0, 0, 27, 0, 0}, want: binder.MethodMetadata{Code: 27, Signature: []string{}}},
		{name: "known nonempty signature", payload: []byte{0, 0, 0, 27, 0, 1, 0, 1, 'I'}, want: binder.MethodMetadata{Code: 27, Signature: []string{"I"}}},
		{name: "missing descriptor", status: 1, wantErr: binder.ErrUnknownDescriptor},
		{name: "missing method", status: 2, wantErr: binder.ErrUnknownMethod},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var framed bytes.Buffer
			require.NoError(t, WriteResponse(&framed, tc.status, tc.payload))
			answer, err := readMethodAnswer(&framed)
			require.NoError(t, err)
			require.Equal(t, tc.want, answer.Metadata)
			err = answer.err(methodName{Descriptor: "test.IDevice", Method: "get"})
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr == binder.ErrUnknownMethod {
				require.NotErrorIs(t, err, binder.ErrUnknownDescriptor)
			}
		})
	}
	for _, payload := range [][]byte{
		{0, 0, 0, 0, 0xff, 0xff},       // no transaction code
		{0, 0, 0, 27, 0, 0, 1},         // trailer after empty signature
		{0, 0, 0, 27, 0, 1, 0, 2, 'I'}, // truncated parameter descriptor
	} {
		var framed bytes.Buffer
		require.NoError(t, WriteResponse(&framed, 0, payload))
		_, err := readMethodAnswer(&framed)
		require.Error(t, err)
	}
}

func TestMethodResolverRejectionIsNotFramingFailureOrAbsence(t *testing.T) {
	t.Parallel()
	var frame bytes.Buffer
	require.NoError(t, WriteResponse(&frame, uint32(methodRejected), []byte("target source is unreadable")))
	answer, err := readMethodAnswer(&frame)
	require.NoError(t, err)
	err = answer.err(methodName{Descriptor: "test.IDevice", Method: "get"})
	require.ErrorAs(t, err, new(binder.MethodResolutionError))
	require.NotErrorIs(t, err, binder.ErrUnknownDescriptor)
}

func TestMethodAnswerRejectsOversizeBeforeReadingBody(t *testing.T) {
	t.Parallel()
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], 4+6+255*(2+1024)+1)
	_, err := readMethodAnswer(bytes.NewReader(header[:]))
	require.ErrorContains(t, err, "response too large")
	require.NotErrorIs(t, err, io.EOF)
}

func TestRemoteMethodMetadataInterleavesWireFeaturesAndRawTransactions(t *testing.T) {
	t.Parallel()
	client, target := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = target.Close() })
	require.NoError(t, target.SetDeadline(time.Now().Add(5*time.Second)))
	targetDone := make(chan error, 1)
	go func() {
		defer target.Close()
		targetDone <- serveMethodMetadataFixture(target)
	}()
	rt := &RemoteTransport{conn: client, featureAnswers: make(map[string]wireFeatureState)}
	const descriptor = "test.IDevice"
	first, err := rt.ResolveMethod(t.Context(), descriptor, "get")
	require.NoError(t, err)
	require.Equal(t, binder.MethodMetadata{Code: 27, Signature: []string{}}, first)
	cached, err := rt.ResolveMethod(t.Context(), descriptor, "get")
	require.NoError(t, err)
	require.Equal(t, first, cached)
	enabled, known := (remoteWireFeatures{transport: rt}).Feature("fixture")
	require.True(t, known)
	require.False(t, enabled)
	request := parcel.New()
	t.Cleanup(func() { require.NoError(t, request.Recycle()) })
	request.WriteInt32(12)
	reply, err := rt.Transact(t.Context(), descriptor, uint32(first.Code), 0, request)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reply.Recycle()) })
	value, err := reply.ReadInt32()
	require.NoError(t, err)
	require.EqualValues(t, 42, value)
	_, err = rt.ResolveMethod(t.Context(), descriptor, "bad-frame")
	require.ErrorContains(t, err, "reading method answer")
	_, err = rt.Transact(t.Context(), descriptor, uint32(first.Code), 0, request)
	require.Error(t, err, "unreliable metadata frame retires the stream")
	require.NoError(t, <-targetDone)
}

func serveMethodMetadataFixture(conn net.Conn) error {
	if err := expectMethodMetadataFixtureQuery(conn, "get"); err != nil {
		return err
	}
	if err := WriteResponse(conn, 0, []byte{0, 0, 0, 27, 0, 0}); err != nil {
		return err
	}
	var marker uint32
	if err := binary.Read(conn, binary.BigEndian, &marker); err != nil {
		return err
	}
	if marker != wireFeatureQueryMarker {
		return fmt.Errorf("expected feature marker, got %x", marker)
	}
	name, err := readWireFeatureQuery(conn)
	if err != nil || name != "fixture" {
		return fmt.Errorf("unexpected feature %q: %v", name, err)
	}
	if err := WriteResponse(conn, 0, []byte{1}); err != nil {
		return err
	}
	descriptor, code, flags, request, err := ReadRequest(conn)
	if err != nil || descriptor != "test.IDevice" || code != 27 || flags != 0 || !bytes.Equal(request, []byte{12, 0, 0, 0}) {
		return fmt.Errorf("unexpected raw transaction %q %d %d %x: %v", descriptor, code, flags, request, err)
	}
	if err := WriteResponse(conn, 0, []byte{42, 0, 0, 0}); err != nil {
		return err
	}
	if err := expectMethodMetadataFixtureQuery(conn, "bad-frame"); err != nil {
		return err
	}
	if err := WriteResponse(conn, 0, []byte{0}); err != nil {
		return err
	}
	var next [1]byte
	if n, err := conn.Read(next[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("malformed metadata did not close the remote stream: got %d bytes, %v", n, err)
	}
	return nil
}

func expectMethodMetadataFixtureQuery(conn net.Conn, method string) error {
	var marker uint32
	if err := binary.Read(conn, binary.BigEndian, &marker); err != nil {
		return err
	}
	if marker != methodQueryMarker {
		return fmt.Errorf("expected method marker, got %x", marker)
	}
	name, err := readMethodQuery(conn)
	if err != nil || name.Descriptor != "test.IDevice" || name.Method != binder.MethodName(method) {
		return fmt.Errorf("unexpected method query %+v: %v", name, err)
	}
	return nil
}

func TestRemoteServiceDiscoverySeparatesPresenceAndFailure(t *testing.T) {
	client, target := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = target.Close() })
	require.NoError(t, target.SetDeadline(time.Now().Add(5*time.Second)))
	done := make(chan error, 1)
	go func() {
		defer target.Close()
		exchanges := []struct {
			name   string
			status uint32
			body   []byte
		}{
			{"", 0, []byte{0, 2, 0, 3, 'o', 'n', 'e', 0, 3, 't', 'w', 'o'}},
			{"one", 0, []byte{1}},
			{"missing", 0, []byte{0}},
			{"denied", 1, []byte("permission denied")},
			{"", 0, []byte{0, 1, 0, 9, 'x'}},
		}
		for _, x := range exchanges {
			frame := make([]byte, 6+len(x.name))
			if _, err := io.ReadFull(target, frame); err != nil {
				done <- err
				return
			}
			if binary.BigEndian.Uint32(frame) != serviceQueryMarker ||
				int(binary.BigEndian.Uint16(frame[4:])) != len(x.name) || string(frame[6:]) != x.name {
				done <- fmt.Errorf("unexpected discovery request %x", frame)
				return
			}
			if err := WriteResponse(target, x.status, x.body); err != nil {
				done <- err
				return
			}
		}
		var scratch [1]byte
		if _, err := target.Read(scratch[:]); err != io.EOF {
			done <- fmt.Errorf("malformed frame did not retire stream: %v", err)
			return
		}
		done <- nil
	}()
	rt := &RemoteTransport{conn: client}
	names, err := rt.ListServices(t.Context())
	require.NoError(t, err)
	require.Equal(t, []servicemanager.ServiceName{"one", "two"}, names)
	found, err := rt.HasService(t.Context(), "one")
	require.NoError(t, err)
	require.True(t, found)
	found, err = rt.HasService(t.Context(), "missing")
	require.NoError(t, err)
	require.False(t, found)
	_, err = rt.HasService(t.Context(), "denied")
	require.ErrorContains(t, err, "permission denied")
	_, err = rt.ListServices(t.Context())
	require.ErrorContains(t, err, "invalid service name length")
	require.NoError(t, <-done)
}
