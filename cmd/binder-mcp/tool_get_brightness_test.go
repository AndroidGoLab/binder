//go:build linux

package main

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/android/hardware/display"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/interop/gadb/proxy"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

type brightnessServices struct {
	ServiceLookup
	svc binder.IBinder
}

func (s brightnessServices) CheckService(_ context.Context, name servicemanager.ServiceName) (binder.IBinder, error) {
	if name != "display" {
		return nil, nil
	}
	return s.svc, nil
}

type brightnessEndpoint struct {
	binder.IBinder
	metadata binder.MethodMetadata
	data     []byte
	sent     int
}

func (b *brightnessEndpoint) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return b.metadata.Code, nil
}
func (b *brightnessEndpoint) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return b.metadata, nil
}
func (*brightnessEndpoint) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{APILevel: 34}
}
func (b *brightnessEndpoint) Transact(_ context.Context, code binder.TransactionCode, _ binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
	b.sent++
	b.data = append([]byte(nil), p.Data()...)
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteFloat32(0.5)
	return reply, nil
}

func TestBrightnessHandlerUsesTargetLayout(t *testing.T) {
	t.Parallel()
	token := parcel.New()
	t.Cleanup(func() { require.NoError(t, token.Recycle()) })
	token.WriteInterfaceToken(display.DescriptorIDisplayManager)
	for _, tc := range []struct {
		name    string
		sig     []string
		extra   int
		failure bool
	}{
		{"stock", []string{"I"}, 4, false}, {"empty", []string{}, 0, false}, {"unsupported", []string{"Ltest/Unknown;"}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := &brightnessEndpoint{metadata: binder.MethodMetadata{Code: 42, Signature: tc.sig}}
			tool := &ToolSet{sm: brightnessServices{svc: endpoint}}
			result, err := tool.handleGetBrightness(t.Context(), mcp.CallToolRequest{})
			require.NoError(t, err)
			if tc.failure {
				require.True(t, result.IsError)
				require.Zero(t, endpoint.sent)
				return
			}
			require.False(t, result.IsError)
			require.Equal(t, 1, endpoint.sent)
			require.Equal(t, append(append([]byte(nil), token.Data()...), make([]byte, tc.extra)...), endpoint.data)
			require.JSONEq(t, `{"brightness":0.5}`, result.Content[0].(mcp.TextContent).Text)
		})
	}
}

func TestBrightnessHandlerLookupFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tool := &ToolSet{sm: newRemoteServiceManager(new(proxy.RemoteTransport))}
	result, err := tool.handleGetBrightness(ctx, mcp.CallToolRequest{})
	require.NoError(t, err)
	require.True(t, result.IsError)
	message := result.Content[0].(mcp.TextContent).Text
	require.Contains(t, message, "looking up display service")
	require.Contains(t, message, context.Canceled.Error())
	require.NotContains(t, message, "display service unavailable")

	tool.sm = brightnessServices{}
	result, err = tool.handleGetBrightness(t.Context(), mcp.CallToolRequest{})
	require.NoError(t, err)
	require.True(t, result.IsError)
	require.Equal(t, "display service unavailable", result.Content[0].(mcp.TextContent).Text)
}
