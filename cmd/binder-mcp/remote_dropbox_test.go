//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/interop/gadb/proxy"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

const dropBoxPeerDescriptor = "com.android.internal.os.IDropBoxManagerService"

const dropBoxPeerToken = "android.os.IServiceManager"

func serveDropBoxInfoFixture(conn net.Conn) error {
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	var hello [16]byte
	if _, err := io.ReadFull(conn, hello[:]); err != nil {
		return err
	}
	if hello != [16]byte{255, 255, 255, 255, 0, 0, 0, 8, 'B', 'C', 'P', '1', 0, 0, 0, 4} {
		return fmt.Errorf("unexpected hello %x", hello)
	}
	caps := [20]byte{'B', 'C', 'P', '1', 0, 0, 0, 4, 0, 0, 0, 34}
	if err := proxy.WriteResponse(conn, 0, caps[:]); err != nil {
		return err
	}
	var query [13]byte
	if _, err := io.ReadFull(conn, query[:]); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(query[:]) != 0xfffffffb || binary.BigEndian.Uint16(query[4:]) != 7 || string(query[6:]) != "dropbox" {
		return fmt.Errorf("unexpected presence query %x", query)
	}
	if err := proxy.WriteResponse(conn, 0, []byte{1}); err != nil {
		return err
	}
	for i := 0; i < 2; i++ {
		desc, code, flags, data, err := proxy.ReadRequest(conn)
		if err != nil {
			return err
		}
		if flags != 0 {
			return fmt.Errorf("unexpected flags: %d", flags)
		}
		switch i {
		case 0:
			if code != uint32(binder.InterfaceTransaction) || len(data) != 0 {
				return fmt.Errorf("expected tokenless interface transaction")
			}
			if desc != dropBoxPeerDescriptor {
				if err := proxy.WriteResponse(conn, 1, nil); err != nil {
					return err
				}
				continue
			}
			reply := parcel.New()
			reply.WriteString16(dropBoxPeerDescriptor)
			if err := proxy.WriteResponse(conn, 0, reply.Data()); err != nil {
				return err
			}
		case 1:
			if code != uint32(binder.FirstCallTransaction) || desc != dropBoxPeerToken {
				return fmt.Errorf("unexpected token-bearing route %s:%d", desc, code)
			}
			token, err := parcel.FromBytes(data).ReadInterfaceToken()
			if err != nil || token != desc {
				return fmt.Errorf("unexpected token %q: %v", token, err)
			}
			if err := proxy.WriteResponse(conn, 0, []byte{7}); err != nil {
				return err
			}
		}
	}
	return nil
}

func TestRemoteDropBoxServiceInfoUsesGeneratedDescriptor(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		c, e := l.Accept()
		if e == nil {
			defer c.Close()
			e = serveDropBoxInfoFixture(c)
		}
		done <- e
	}()
	rt, err := proxy.NewRemoteTransport(l.Addr().String())
	require.NoError(t, err)
	defer rt.Close()
	manager := newRemoteServiceManager(rt)
	ts := &ToolSet{sm: manager}
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"service": "dropbox"}
	result, err := ts.handleGetServiceInfo(t.Context(), req)
	// A legitimate token remains authoritative even if the cached name differs.
	service := &remoteIBinder{rsm: manager, serviceName: "dropbox"}
	data := parcel.New()
	defer data.Recycle()
	data.WriteInterfaceToken(dropBoxPeerToken)
	reply, txErr := service.Transact(t.Context(), binder.FirstCallTransaction, 0, data)
	require.NoError(t, <-done)
	require.NoError(t, txErr)
	require.Equal(t, []byte{7}, reply.Data())
	require.NoError(t, reply.Recycle())
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.Contains(t, result.Content[0].(mcp.TextContent).Text, dropBoxPeerDescriptor)
}
