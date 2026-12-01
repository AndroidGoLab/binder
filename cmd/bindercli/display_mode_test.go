//go:build linux

package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/cmd/bindercli/conn"
	cancli "github.com/AndroidGoLab/binder/cmd/bindercli/gen/android_hardware_automotive_can"
	displaycli "github.com/AndroidGoLab/binder/cmd/bindercli/gen/android_hardware_display"
	sharedcli "github.com/AndroidGoLab/binder/cmd/bindercli/gen/android_net_wifi_sharedconnectivity_service"
	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// displayCLITransport supplies one service and a handwritten result parcel.
//
// Example: tests execute the actual generated command without a Binder device.
type displayCLITransport struct {
	binder.VersionAwareTransport
	request []byte
	reply   *parcel.Parcel
}

// ResolveCode supplies compiled-compatible transaction selection to the CLI fixture.
//
// Example: the service-manager and display fixture route by binder handle.
func (*displayCLITransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}

// APILevel selects AIDL service-manager lookup.
//
// Example: the fixture reply starts with an AIDL status word.
func (*displayCLITransport) APILevel() int { return 0 }

// ResolveMethodSignature keeps the generated command on the compiled signature.
//
// Example: the display ID is passed using the emitted int32 input.
func (*displayCLITransport) ResolveMethodSignature(context.Context, string, string) []string {
	return nil
}

// Transact returns either a service binder or the pending display reply.
//
// Example: normal ServiceManager lookup passes through the transport.
func (f *displayCLITransport) Transact(_ context.Context, handle uint32, _ binder.TransactionCode, _ binder.TransactionFlags, request *parcel.Parcel) (*parcel.Parcel, error) {
	if handle != 0 {
		f.request = append(f.request[:0], request.Data()...)
		return f.reply, nil
	}
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteStrongBinder(7)
	return reply, nil
}

// TestDisplayModeCLIUsesDecodedPresence exercises the generated Cobra command.
//
// Example: a present-but-truncated reply fails without emitting present=true.
func TestDisplayModeCLIUsesDecodedPresence(t *testing.T) {
	t.Parallel()
	for _, getter := range []string{"get-user-preferred-display-mode", "get-system-preferred-display-mode"} {
		for _, body := range []string{"null", "full", "marker-only", "truncated", "remote-error"} {
			reply := parcel.New()
			if body == "remote-error" {
				binder.WriteStatus(reply, parcel.ErrIncompleteCodec)
			} else {
				binder.WriteStatus(reply, nil)
			}
			if body == "null" {
				reply.WriteInt32(0)
			} else {
				reply.WriteInt32(1)
			}
			if body == "full" || body == "truncated" {
				for _, n := range []int32{9, 1920, 1080} {
					reply.WriteInt32(n)
				}
				reply.WriteFloat32(60)
				reply.WriteFloat32(60)
				reply.WriteInt32(1)
				reply.WriteFloat32(30)
				reply.WriteInt32(1)
				if body == "full" {
					reply.WriteInt32(2)
				}
			}
			var out bytes.Buffer
			root := &cobra.Command{Use: "bindercli", SilenceErrors: true, SilenceUsage: true}
			root.PersistentFlags().String("format", "json", "")
			root.SetOut(&out)
			displaycli.Register(root)
			root.SetArgs([]string{"android.hardware.display.IDisplayManager", getter, "--service-name=display", "--displayId=7"})
			err := root.ExecuteContext(conn.WithTransport(t.Context(), &displayCLITransport{reply: reply}))
			switch body {
			case "null":
				require.NoError(t, err, getter)
				require.JSONEq(t, `{"present":false}`, out.String())
			case "full":
				require.NoError(t, err, getter)
				require.JSONEq(t, `{"present":true}`, out.String())
			default:
				require.Error(t, err, getter)
				require.Empty(t, out.String())
				if body == "remote-error" {
					var status *aidlerrors.StatusError
					require.ErrorAs(t, err, &status)
					require.NotErrorIs(t, err, parcel.ErrIncompleteCodec)
				}
			}
		}
	}
}

// TestCLIIncompleteScalarAndListPreserveErrors exercises still-nominal replies.
//
// Example: an empty hotspot list is valid, but a present undecodable hotspot fails.
func TestCLIIncompleteScalarAndListPreserveErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method string
		words  []int32
		want   string
	}{
		{"get-settings-state", []int32{0}, `{"result":null}`},
		{"get-settings-state", []int32{1}, ""},
		{"get-hotspot-networks", []int32{-1}, `{"result":null}`},
		{"get-hotspot-networks", []int32{0}, `{"result":[]}`},
		{"get-hotspot-networks", []int32{1, 1}, ""},
	} {
		reply := parcel.New()
		binder.WriteStatus(reply, nil)
		for _, word := range tc.words {
			reply.WriteInt32(word)
		}
		var out bytes.Buffer
		root := &cobra.Command{Use: "bindercli", SilenceErrors: true, SilenceUsage: true}
		root.PersistentFlags().String("format", "json", "")
		root.SetOut(&out)
		sharedcli.Register(root)
		root.SetArgs([]string{"android.net.wifi.sharedconnectivity.service.ISharedConnectivityService", tc.method, "--service-name=shared"})
		err := root.ExecuteContext(conn.WithTransport(t.Context(), &displayCLITransport{reply: reply}))
		if tc.want == "" {
			require.ErrorIs(t, err, parcel.ErrIncompleteCodec)
			require.Empty(t, out.String())
			continue
		}
		require.NoError(t, err)
		require.JSONEq(t, tc.want, out.String())
	}
}

// TestCLIUnionTagFlag selects the actual native CAN union arm.
//
// Example: the request body carries the native interface name can0.
func TestCLIUnionTagFlag(t *testing.T) {
	t.Parallel()
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteString16("ok")
	transport := &displayCLITransport{reply: reply}
	root := &cobra.Command{Use: "bindercli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("format", "json", "")
	var out bytes.Buffer
	root.SetOut(&out)
	cancli.Register(root)
	root.SetArgs([]string{"android.hardware.automotive.can.ICanController", "up-bus", "--service-name=can", "--config-interface-id-tag=1", "--config-interface-id-nativeif-interface-id-ifname=can0"})
	require.NoError(t, root.ExecuteContext(conn.WithTransport(t.Context(), transport)))
	require.Contains(t, string(transport.request), "c\x00a\x00n\x000\x00")
}

// TestDisplayModeCLIClearWritesNull checks the command's omitted preference.
//
// Example: display 7 followed by the zero object marker clears the preference.
func TestDisplayModeCLIClearWritesNull(t *testing.T) {
	t.Parallel()
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	transport := &displayCLITransport{reply: reply}
	root := &cobra.Command{Use: "bindercli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("format", "json", "")
	var out bytes.Buffer
	root.SetOut(&out)
	displaycli.Register(root)
	root.SetArgs([]string{"android.hardware.display.IDisplayManager", "set-user-preferred-display-mode", "--service-name=display", "--displayId=7"})
	require.NoError(t, root.ExecuteContext(conn.WithTransport(t.Context(), transport)))
	require.GreaterOrEqual(t, len(transport.request), 8)
	require.Equal(t, []byte{7, 0, 0, 0, 0, 0, 0, 0}, transport.request[len(transport.request)-8:])
}

// TestCLIRejectsInvalidUnionTagBeforeTransact checks the generated Cobra route.
//
// Example: an unknown CAN arm cannot send a partially encoded request.
func TestCLIRejectsInvalidUnionTagBeforeTransact(t *testing.T) {
	t.Parallel()
	transport := &displayCLITransport{}
	root := &cobra.Command{Use: "bindercli", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().String("format", "json", "")
	var out bytes.Buffer
	root.SetOut(&out)
	cancli.Register(root)
	root.SetArgs([]string{"android.hardware.automotive.can.ICanController", "up-bus", "--service-name=can", "--config-interface-id-tag=999"})
	require.Error(t, root.ExecuteContext(conn.WithTransport(t.Context(), transport)))
	require.Empty(t, transport.request)
	require.Empty(t, out.String())
}

func (t *displayCLITransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
