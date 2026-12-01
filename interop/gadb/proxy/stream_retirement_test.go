package proxy

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMalformedRawOrFeatureRetiresStream(t *testing.T) {
	for _, feature := range []bool{false, true} {
		name := "raw"
		if feature {
			name = "feature"
		}
		t.Run(name, func(t *testing.T) {
			client, target := net.Pipe()
			defer client.Close()
			defer target.Close()
			require.NoError(t, target.SetDeadline(time.Now().Add(time.Second)))
			rt := &RemoteTransport{conn: client, featureAnswers: map[string]wireFeatureState{}}
			done := make(chan error, 1)
			go func() {
				defer target.Close()
				if feature {
					var marker uint32
					if err := binary.Read(target, binary.BigEndian, &marker); err != nil {
						done <- err
						return
					}
					if _, err := readWireFeatureQuery(target); err != nil {
						done <- err
						return
					}
				} else if _, _, _, _, err := ReadRequest(target); err != nil {
					done <- err
					return
				}
				var header [4]byte
				binary.BigEndian.PutUint32(header[:], 1)
				if _, err := target.Write(header[:]); err != nil {
					done <- err
					return
				}
				var next [1]byte
				_, err := target.Read(next[:])
				done <- err
			}()
			if feature {
				_, known := (remoteWireFeatures{transport: rt}).Feature("fixture")
				require.False(t, known)
			} else {
				_, err := rt.Transact(t.Context(), "test.IDevice", 7, 0, nil)
				require.Error(t, err)
			}
			_, err := rt.ResolveMethod(t.Context(), "test.IDevice", "get")
			require.Error(t, err)
			_, err = rt.Transact(t.Context(), "test.IDevice", 7, 0, nil)
			require.Error(t, err)
			require.ErrorIs(t, <-done, io.EOF)
		})
	}
}

func TestRawDomainFailureKeepsConnectionUsable(t *testing.T) {
	t.Parallel()
	client, target := net.Pipe()
	defer client.Close()
	defer target.Close()
	require.NoError(t, target.SetDeadline(time.Now().Add(time.Second)))
	rt := &RemoteTransport{conn: client}
	done := make(chan error, 1)
	go func() {
		defer target.Close()
		for i, status := range []uint32{statusTransactFailed, 0} {
			_, _, _, _, err := ReadRequest(target)
			if err == nil {
				var data []byte
				if i != 0 {
					data = []byte{7}
				}
				err = WriteResponse(target, status, data)
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	_, err := rt.Transact(t.Context(), "test.IDevice", 7, 0, nil)
	require.ErrorAs(t, err, new(*TransactError))
	reply, err := rt.Transact(t.Context(), "test.IDevice", 7, 0, nil)
	require.NoError(t, err)
	require.Equal(t, []byte{7}, reply.Data())
	require.NoError(t, reply.Recycle())
	require.NoError(t, <-done)
}
