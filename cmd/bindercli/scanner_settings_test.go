//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/android/net/wifi/nl80211"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/cmd/bindercli/conn"
	scannercli "github.com/AndroidGoLab/binder/cmd/bindercli/gen/android_net_wifi_nl80211"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// scannerSettingsCases binds a Cobra invocation and scanner response to independent request bytes.
//
// Example: 01 00 00 00 is the presence word; the next word is the scan type, not a body size.
var scannerSettingsCases = []struct {
	command, flag, input, wire, result string
	code                               binder.TransactionCode
}{
	{"scan", "scan-settings", `{"ScanType":2,"Enable6GhzRnr":true,"ChannelSettings":[{"Frequency":2412},{"Frequency":5975}],"HiddenNetworks":[{"Ssid":"AAEC"}],"VendorIes":"3a8="}`,
		"01000000 02000000 01000000 02000000 01000000 6c090000 01000000 57170000 01000000 01000000 03000000 00010200 02000000 ddaf0000", `{"result":false}`, 4},
	{"scan-request", "scan-settings", `{"ScanType":1}`,
		"01000000 01000000 00000000 00000000 00000000 00000000", `{"result":2}`, 5},
	{"start-pno-scan", "pno-settings", `{"IntervalMs":4294967298,"Min2gRssi":-70,"Min5gRssi":-71,"Min6gRssi":-72,"ScanIterations":3,"ScanIntervalMultiplier":4,"PnoNetworks":[{"IsHidden":true,"Ssid":"+/w=","Frequencies":[2412,5975]},{"Ssid":"AA=="}]}`,
		"01000000 0200000001000000 baffffff b9ffffff b8ffffff 03000000 04000000 02000000 01000000 01000000 02000000 fbfc0000 02000000 6c090000 57170000 01000000 00000000 01000000 00000000 00000000", `{"result":true}`, 10},
	{"start-pno-scan", "pno-settings", `{}`,
		"01000000 0000000000000000 00000000 00000000 00000000 00000000 00000000 00000000", `{"result":true}`, 10},
}

// scannerTestWire parses hand-assembled native wire bytes.
//
// Example: each space-separated word preserves the source field order.
func scannerTestWire(t *testing.T, wire string) []byte {
	t.Helper()
	data, err := hex.DecodeString(strings.ReplaceAll(wire, " ", ""))
	require.NoError(t, err)
	return data
}

// scannerSettingsServer records values dispatched by the real generated scanner stub.
//
// Example: ScanRequest responds with the scanner's busy status, not a synthetic CLI success.
type scannerSettingsServer struct {
	nl80211.IWifiScannerImpl
	scan *nl80211.SingleScanSettings
	pno  *nl80211.PnoSettings
}

// Scan records the decoded settings and returns a scanner refusal.
//
// Example: an unsuccessful scan remains distinguishable from a transaction error.
func (s *scannerSettingsServer) Scan(_ context.Context, settings *nl80211.SingleScanSettings) (bool, error) {
	s.scan = settings
	return false, nil
}

// ScanRequest records the decoded settings and returns a scanner status.
//
// Example: a busy scanner returns status 2.
func (s *scannerSettingsServer) ScanRequest(_ context.Context, settings *nl80211.SingleScanSettings) (int32, error) {
	s.scan = settings
	return nl80211.IWifiScannerImplScanStatusFailedBusy, nil
}

// StartPnoScan records the decoded PNO settings and returns scanner acceptance.
//
// Example: the decoded network retains its frequencies and SSID bytes.
func (s *scannerSettingsServer) StartPnoScan(_ context.Context, settings *nl80211.PnoSettings) (bool, error) {
	s.pno = settings
	return true, nil
}

// scannerSettingsTransport supplies the service-manager and wificond Binder chain.
//
// Example: only a handle obtained from GetWifiScannerImpl reaches the real scanner stub.
type scannerSettingsTransport struct {
	binder.VersionAwareTransport
	t         *testing.T
	wantCode  binder.TransactionCode
	wantWire  []byte
	stub      *nl80211.WifiScannerImplStub
	calls     int
	signature []string
}

// APILevel keeps service-manager replies on the status-prefixed format.
//
// Example: service lookup reads the status before its binder handle.
func (*scannerSettingsTransport) APILevel() int { return 35 }

// ResolveMethodSignature uses the compiled signatures of the pinned methods.
//
// Example: Scan emits precisely its SingleScanSettings argument.
func (f *scannerSettingsTransport) ResolveMethodSignature(context.Context, string, string) []string {
	return f.signature
}

// ResolveCode returns the fixture's transaction codes for discovery and scanner calls.
//
// Example: the native scanner's scanRequest ordinal resolves to 5.
func (*scannerSettingsTransport) ResolveCode(
	_ context.Context,
	descriptor string,
	method string,
) (binder.TransactionCode, error) {
	switch descriptor + "." + method {
	case "android.os.IServiceManager.checkService":
		return 1, nil
	case nl80211.DescriptorIWificond + ".GetClientInterfaces":
		return binder.FirstCallTransaction + 5, nil
	case nl80211.DescriptorIClientInterface + ".getInterfaceName":
		return 4, nil
	case nl80211.DescriptorIClientInterface + ".getWifiScannerImpl", nl80211.DescriptorIWifiScannerImpl + ".scanRequest":
		return 5, nil
	case nl80211.DescriptorIWifiScannerImpl + ".scan":
		return 4, nil
	case nl80211.DescriptorIWifiScannerImpl + ".startPnoScan":
		return 10, nil
	default:
		return 0, fmt.Errorf("unexpected transaction %s.%s", descriptor, method)
	}
}

// Transact emulates the remote handles and dispatches validated scanner bytes to the generated stub.
//
// Example: a missing handle or incorrect body fails before application dispatch.
func (f *scannerSettingsTransport) Transact(
	ctx context.Context,
	handle uint32,
	code binder.TransactionCode,
	flags binder.TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	require.Equal(f.t, binder.FlagAcceptFDs, flags)
	descriptor, err := data.ReadInterfaceToken()
	require.NoError(f.t, err)
	if handle == 3 {
		require.Equal(f.t, nl80211.DescriptorIWifiScannerImpl, descriptor)
		require.Equal(f.t, f.wantCode, code)
		require.Equal(f.t, f.wantWire, data.Data()[data.Position():])
		f.calls++
		data.SetPosition(0)
		return f.stub.OnTransaction(ctx, code, data)
	}

	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	switch handle {
	case 0:
		require.Equal(f.t, "android.os.IServiceManager", descriptor)
		name, err := data.ReadString16()
		require.NoError(f.t, err)
		require.Equal(f.t, "wifinl80211", name)
		reply.WriteStrongBinder(1)
	case 1:
		require.Equal(f.t, nl80211.DescriptorIWificond, descriptor)
		require.Equal(f.t, binder.FirstCallTransaction+5, code)
		reply.WriteInt32(1)
		reply.WriteStrongBinder(2)
	case 2:
		require.Equal(f.t, nl80211.DescriptorIClientInterface, descriptor)
		switch code {
		case 4:
			reply.WriteString16("wlan0")
		case 5:
			reply.WriteStrongBinder(3)
		default:
			return nil, fmt.Errorf("unexpected client transaction %d", code)
		}
	default:
		return nil, fmt.Errorf("unexpected binder handle %d", handle)
	}
	return reply, nil
}

// TestScannerSettingsCLIWire exercises the generated Cobra, proxy, discovery, and stub path.
//
// Example: populated PNO settings encode integer frequencies, while missing settings never transact.
func TestScannerSettingsCLIWire(t *testing.T) {
	t.Parallel()
	for _, tc := range scannerSettingsCases {
		for _, input := range []struct {
			body          string
			interfaceName string
			valid         bool
		}{
			{body: tc.input, valid: true},
			{body: "null"},
			{},
			{body: "{"},
			{body: tc.input, interfaceName: "absent0"},
		} {
			server := new(scannerSettingsServer)
			transport := &scannerSettingsTransport{t: t, wantCode: tc.code, wantWire: scannerTestWire(t, tc.wire), stub: &nl80211.WifiScannerImplStub{Impl: server}}
			var out bytes.Buffer
			root := &cobra.Command{Use: "bindercli", SilenceErrors: true, SilenceUsage: true}
			root.PersistentFlags().String("format", "json", "")
			root.SetOut(&out)
			scannercli.Register(root)
			args := []string{nl80211.DescriptorIWifiScannerImpl, tc.command}
			interfaceName := input.interfaceName
			if tc.command == "start-pno-scan" && interfaceName == "" {
				interfaceName = "wlan0"
				args = append(args, "--service-name=wifinl80211")
			}
			if interfaceName != "" {
				args = append(args, "--interface="+interfaceName)
			}
			if input.body != "" {
				args = append(args, "--"+tc.flag+"="+input.body)
			}
			root.SetArgs(args)
			err := root.ExecuteContext(conn.WithTransport(t.Context(), transport))
			if !input.valid {
				require.Error(t, err, tc.command)
				require.Zero(t, transport.calls)
				require.Empty(t, out.String())
				continue
			}
			require.NoError(t, err, tc.command)
			require.Equal(t, 1, transport.calls)
			require.JSONEq(t, tc.result, out.String())
			switch tc.command {
			case "scan":
				require.Equal(t, &nl80211.SingleScanSettings{
					ScanType:        2,
					Enable6GhzRnr:   true,
					ChannelSettings: []nl80211.ChannelSettings{{Frequency: 2412}, {Frequency: 5975}},
					HiddenNetworks:  []nl80211.HiddenNetwork{{Ssid: []byte{0, 1, 2}}},
					VendorIes:       []byte{0xdd, 0xaf},
				}, server.scan)
			case "scan-request":
				require.NotNil(t, server.scan)
				require.EqualValues(t, 1, server.scan.ScanType)
				require.Empty(t, server.scan.ChannelSettings)
				require.Empty(t, server.scan.HiddenNetworks)
				require.Empty(t, server.scan.VendorIes)
			case "start-pno-scan":
				require.NotNil(t, server.pno)
				if tc.input == "{}" {
					require.Equal(t, &nl80211.PnoSettings{}, server.pno)
					continue
				}
				require.Equal(t, int64(4294967298), server.pno.IntervalMs)
				require.EqualValues(t, -70, server.pno.Min2gRssi)
				require.EqualValues(t, -71, server.pno.Min5gRssi)
				require.EqualValues(t, -72, server.pno.Min6gRssi)
				require.EqualValues(t, 3, server.pno.ScanIterations)
				require.EqualValues(t, 4, server.pno.ScanIntervalMultiplier)
				require.Len(t, server.pno.PnoNetworks, 2)
				require.Equal(t, nl80211.PnoNetwork{IsHidden: true, Ssid: []byte{0xfb, 0xfc}, Frequencies: []int32{2412, 5975}}, server.pno.PnoNetworks[0])
				require.Equal(t, []byte{0}, server.pno.PnoNetworks[1].Ssid)
				require.Empty(t, server.pno.PnoNetworks[1].Frequencies)
			}
		}
	}
}

// TestScannerSettingsRequiredInput verifies both writers and native Binder envelope readers reject bad requests.
//
// Example: null and other non-1 markers may not dispatch ScannerImpl.
func TestScannerSettingsRequiredInput(t *testing.T) {
	t.Parallel()
	server := new(scannerSettingsServer)
	stub := &nl80211.WifiScannerImplStub{Impl: server}
	transport := &scannerSettingsTransport{t: t}
	remote := binder.NewProxyBinder(transport, binder.CallerIdentity{}, 3)
	proxy := nl80211.NewWifiScannerImplProxy(remote)
	_, err := proxy.Scan(t.Context(), nil)
	require.Error(t, err)
	_, err = proxy.ScanRequest(t.Context(), nil)
	require.Error(t, err)
	_, err = proxy.StartPnoScan(t.Context(), nil)
	require.Error(t, err)
	_, err = proxy.Scan(t.Context(), &nl80211.SingleScanSettings{ScanType: -1})
	require.Error(t, err)
	transport.signature = []string{"I"}
	_, err = proxy.ScanRequest(t.Context(), &nl80211.SingleScanSettings{ScanType: 1})
	require.Error(t, err)
	require.Zero(t, transport.calls)
	for _, tc := range scannerSettingsCases {
		valid := scannerTestWire(t, tc.wire)
		badBodies := [][]byte{{0, 0, 0, 0}, {2, 0, 0, 0}, valid[:len(valid)-1]}
		switch {
		case tc.command == "scan":
			wrongMarker := bytes.Clone(valid)
			wrongMarker[16] = 0
			badBodies = append(badBodies, wrongMarker)
		case tc.command == "start-pno-scan" && tc.input != "{}":
			wrongMarker := bytes.Clone(valid)
			wrongMarker[36] = 2
			badBodies = append(badBodies, wrongMarker)
		}
		for _, body := range badBodies {
			request := parcel.New()
			request.WriteInterfaceToken(nl80211.DescriptorIWifiScannerImpl)
			// Append without Parcel padding to preserve a genuinely truncated body.
			request = parcel.FromBytes(append(request.Data(), body...))
			_, err := stub.OnTransaction(t.Context(), tc.code, request)
			require.Error(t, err, tc.command)
		}
	}
	require.Nil(t, server.scan)
	require.Nil(t, server.pno)
}

func (t *scannerSettingsTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
