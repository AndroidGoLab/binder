package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndroidGoLab/binder/android/hardware/power/stats"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

type api29Endpoint struct {
	binder.IBinder
	rt        *RemoteTransport
	original  []byte
	unchanged bool
}

func (e *api29Endpoint) ProtocolCapabilities() binder.ProtocolCapabilities {
	return e.rt.ProtocolCapabilities()
}

func (*api29Endpoint) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return binder.MethodMetadata{Code: 51, Signature: []string{"Landroid/os/IBinder;"}}, nil
}

func (e *api29Endpoint) Transact(ctx context.Context, code binder.TransactionCode, flags binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	e.original = append([]byte(nil), data.Data()...)
	reply, err := e.rt.Transact(ctx, stats.DescriptorIPowerStats, uint32(code), uint32(flags), data)
	e.unchanged = string(e.original) == string(data.Data())
	return reply, err
}

func TestGeneratedBinderDefaultAcrossRemoteBytes(t *testing.T) {
	for _, tc := range []struct {
		name             string
		api, binderWidth int
	}{{"API29", 29, 24}, {"modern", 34, 28}, {"unknown", 0, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			client, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			require.NoError(t, peer.SetDeadline(time.Now().Add(time.Second)))
			rt := &RemoteTransport{conn: client, capabilities: binder.ProtocolCapabilities{APILevel: tc.api}}
			endpoint := &api29Endpoint{rt: rt}
			call := func() error { _, err := stats.NewPowerStatsProxy(endpoint).GetEnergyMeterInfo(t.Context()); return err }
			if tc.api == 0 {
				require.ErrorIs(t, call(), binder.ErrSignatureMismatch)
				require.Nil(t, endpoint.original)
				return
			}
			done := make(chan error, 1)
			go func() { done <- call() }()
			d, code, flags, data, err := ReadRequest(peer)
			require.NoError(t, err)
			require.Equal(t, stats.DescriptorIPowerStats, d)
			require.Equal(t, uint32(51), code)
			require.Zero(t, flags)
			tok := parcel.New()
			tok.WriteInterfaceToken(d)
			defer tok.Recycle()
			wantToken := tok.Data()
			if tc.api == 29 {
				wantToken = append(append([]byte(nil), wantToken[:8]...), wantToken[12:]...)
			}
			require.Len(t, data, len(wantToken)+tc.binderWidth)
			require.Equal(t, wantToken, data[:len(wantToken)])
			null := parcel.New()
			defer null.Recycle()
			if tc.api == 29 {
				null.WriteNullStrongBinderLegacy()
			} else {
				null.WriteNullStrongBinder()
			}
			require.Equal(t, null.Data(), data[len(wantToken):])
			reply := parcel.New()
			defer reply.Recycle()
			binder.WriteStatus(reply, nil)
			reply.WriteInt32(0)
			require.NoError(t, WriteResponse(peer, 0, reply.Data()))
			require.NoError(t, <-done)
			require.True(t, endpoint.unchanged)
			require.Equal(t, tok.Data(), endpoint.original[:len(tok.Data())])
			raw := parcel.FromBytes(tok.Data())
			defer raw.Recycle()
			go func() {
				p, err := rt.Transact(t.Context(), d, 1, 0, raw)
				if p != nil {
					err = p.Recycle()
				}
				done <- err
			}()
			_, _, _, data, err = ReadRequest(peer)
			require.NoError(t, err)
			require.Equal(t, tok.Data(), data)
			require.NoError(t, WriteResponse(peer, 0, reply.Data()))
			require.NoError(t, <-done)
		})
	}
}

type requestBudgetConn struct {
	net.Conn
	reply      *bytes.Reader
	writes     int
	length     int
	bodyLength uint32
}

func (c *requestBudgetConn) Read(p []byte) (int, error) { return c.reply.Read(p) }

func (c *requestBudgetConn) Write(p []byte) (int, error) {
	c.writes++
	c.length = len(p)
	c.bodyLength = binary.BigEndian.Uint32(p)
	return len(p), nil
}

func TestAPI29RawProjectedRequestBudget(t *testing.T) {
	const descriptor = "test.IFitXYZ"
	p := parcel.New()
	t.Cleanup(func() { require.NoError(t, p.Recycle()) })
	p.WriteInterfaceToken(descriptor)
	p.WriteRawBytes(make([]byte, maxMessageLen-rawRequestHeaderBytes-len(descriptor)-len(p.Data())+4))
	var response bytes.Buffer
	require.NoError(t, WriteResponse(&response, 0, nil))
	conn := &requestBudgetConn{reply: bytes.NewReader(response.Bytes())}
	rt := &RemoteTransport{conn: conn, capabilities: binder.ProtocolCapabilities{APILevel: binder.APILevelAndroid10}}
	reply, err := rt.Transact(t.Context(), descriptor+"!", 3, 0, p)
	require.ErrorContains(t, err, "transaction request exceeds")
	require.Nil(t, reply)
	require.Zero(t, conn.writes)
	reply, err = rt.Transact(t.Context(), descriptor, 3, 0, p)
	require.NoError(t, err)
	require.NoError(t, reply.Recycle())
	require.Equal(t, 1, conn.writes)
	require.Equal(t, maxMessageLen+4, conn.length)
	require.EqualValues(t, maxMessageLen, conn.bodyLength)
}

type heldRawExchange struct {
	net.Conn
	reply   *bytes.Reader
	reading chan struct{}
	release chan struct{}
	writes  atomic.Int32
	reads   atomic.Int32
}

func (c *heldRawExchange) Write(b []byte) (int, error) {
	c.writes.Add(1)
	return len(b), nil
}

func (c *heldRawExchange) Read(b []byte) (int, error) {
	if c.reads.Add(1) == 1 {
		close(c.reading)
		<-c.release
	}
	return c.reply.Read(b)
}

func TestRemoteRawRequestBudgetDuringExchange(t *testing.T) {
	const descriptor = "test.IService"
	var response bytes.Buffer
	require.NoError(t, WriteResponse(&response, 0, []byte{7}))
	conn := &heldRawExchange{reply: bytes.NewReader(response.Bytes()), reading: make(chan struct{}), release: make(chan struct{})}
	rt := &RemoteTransport{conn: conn}
	type result struct {
		reply *parcel.Parcel
		err   error
	}
	admitted := make(chan result, 1)
	rejected := make(chan result, 1)
	oversized := parcel.FromBytes(make([]byte, maxMessageLen-rawRequestHeaderBytes-len(descriptor)+1))
	defer func() { require.NoError(t, oversized.Recycle()) }()
	go func() {
		reply, err := rt.Transact(context.Background(), descriptor, 1, 0, nil)
		admitted <- result{reply, err}
	}()
	started := false
	var bad result
	beforeRelease := false
	watchdog := time.NewTimer(time.Second)
	defer watchdog.Stop()
	select {
	case <-conn.reading:
		started = true
		go func() {
			reply, err := rt.Transact(context.Background(), descriptor, 2, 0, oversized)
			rejected <- result{reply, err}
		}()
		select {
		case bad = <-rejected:
			beforeRelease = true
		case <-watchdog.C:
		}
	case <-watchdog.C:
	}
	writes, reads := conn.writes.Load(), conn.reads.Load()
	close(conn.release)
	good := <-admitted
	if started && !beforeRelease {
		bad = <-rejected
	}
	if good.reply != nil {
		defer func() { require.NoError(t, good.reply.Recycle()) }()
	}
	if bad.reply != nil {
		defer func() { require.NoError(t, bad.reply.Recycle()) }()
	}
	require.True(t, started, "ordinary transaction did not reach its read")
	require.NoError(t, good.err)
	require.NotNil(t, good.reply)
	require.Equal(t, []byte{7}, good.reply.Data())
	require.Nil(t, bad.reply)
	require.ErrorContains(t, bad.err, "transaction request exceeds")
	require.EqualValues(t, 1, writes)
	require.EqualValues(t, 1, reads)
	require.EqualValues(t, 1, conn.writes.Load())
	require.True(t, beforeRelease, "size decision was not made before releasing the admitted exchange")
}
