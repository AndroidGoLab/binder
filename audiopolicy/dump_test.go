package audiopolicy

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return data
}

// withPrintedTypeAddress fills TypeAddress as both phones print it:
// "<type>, @:<address>", even for an empty address.
func withPrintedTypeAddress(devices map[int32]DumpDevice) map[int32]DumpDevice {
	for id, d := range devices {
		d.TypeAddress = d.LegacyType + ", @:" + d.Address
		devices[id] = d
	}
	return devices
}

// Fixtures are `dumpsys media.audio_policy` output captured as shell.
func TestParseDumpDevicesFlip8(t *testing.T) {
	got, err := ParseDumpDevices(readFixture(t, "dump-R5GL735EGVK.txt"))
	require.NoError(t, err)
	require.Equal(t, withPrintedTypeAddress(map[int32]DumpDevice{
		2:  {ID: 2, TagName: "Earpiece", LegacyType: "AUDIO_DEVICE_OUT_EARPIECE"},
		3:  {ID: 3, TagName: "Speaker", LegacyType: "AUDIO_DEVICE_OUT_SPEAKER"},
		13: {ID: 13, TagName: "Telephony Tx", LegacyType: "AUDIO_DEVICE_OUT_TELEPHONY_TX"},
		18: {ID: 18, TagName: "Built-In Mic", LegacyType: "AUDIO_DEVICE_IN_BUILTIN_MIC", Address: "bottom"},
		25: {ID: 25, TagName: "Telephony Rx", LegacyType: "AUDIO_DEVICE_IN_TELEPHONY_RX"},
		19: {ID: 19, TagName: "Built-In Back Mic", LegacyType: "AUDIO_DEVICE_IN_BACK_MIC", Address: "back"},
		// Samsung vendor type, absent from the AOSP table.
		20: {ID: 20, TagName: "Built-In 2 Mic", LegacyType: "AUDIO_DEVICE_IN_2MIC"},
		27: {ID: 27, TagName: "Remote Submix In", LegacyType: "AUDIO_DEVICE_IN_REMOTE_SUBMIX", Address: "0"},
		22: {ID: 22, TagName: "Echo-Reference In", LegacyType: "AUDIO_DEVICE_IN_ECHO_REFERENCE"},
	}), got)
}

func TestParseDumpDevicesPixel(t *testing.T) {
	got, err := ParseDumpDevices(readFixture(t, "dump-37261FDJG00163.txt"))
	require.NoError(t, err)
	require.Equal(t, withPrintedTypeAddress(map[int32]DumpDevice{
		2:  {ID: 2, TagName: "speaker-earpiece", LegacyType: "AUDIO_DEVICE_OUT_EARPIECE"},
		3:  {ID: 3, TagName: "speaker", LegacyType: "AUDIO_DEVICE_OUT_SPEAKER"},
		4:  {ID: 4, TagName: "speaker-safe", LegacyType: "AUDIO_DEVICE_OUT_SPEAKER_SAFE"},
		18: {ID: 18, TagName: "telephony-tx", LegacyType: "AUDIO_DEVICE_OUT_TELEPHONY_TX"},
		21: {ID: 21, TagName: "microphones", LegacyType: "AUDIO_DEVICE_IN_BUILTIN_MIC", Address: "bottom"},
		22: {ID: 22, TagName: "back-microphones", LegacyType: "AUDIO_DEVICE_IN_BACK_MIC", Address: "back"},
		27: {ID: 27, TagName: "telephony-rx", LegacyType: "AUDIO_DEVICE_IN_TELEPHONY_RX"},
		31: {ID: 31, TagName: "echo-reference", LegacyType: "AUDIO_DEVICE_IN_ECHO_REFERENCE"},
		33: {ID: 33, TagName: "Remote Submix In", LegacyType: "AUDIO_DEVICE_IN_REMOTE_SUBMIX", Address: "0"},
	}), got)
}

func TestParseDumpDevicesLineForms(t *testing.T) {
	dump := "" +
		// Untagged (DeviceDescriptor with an empty tag name).
		"  1. Port ID: 40; {AUDIO_DEVICE_OUT_BLUETOOTH_A2DP, @:00:11:22:33:44:55}\n" +
		// Tag and address with separators in them.
		"  2. Port ID: 41; \"a\"; b\"; {AUDIO_DEVICE_OUT_BUS, @:bus0_{media}}\n" +
		// Same port listed again in another section.
		"        1. Port ID: 40; {AUDIO_DEVICE_OUT_BLUETOOTH_A2DP, @:00:11:22:33:44:55}\n" +
		// Type alone, without ", @:" (toString form for an empty address).
		"  3. Port ID: 42; \"Built-In 2 Mic\"; {AUDIO_DEVICE_IN_2MIC}\n" +
		// Not device descriptors: no ID, patches, mix ports.
		"        3. \"BT SCO\"; {AUDIO_DEVICE_OUT_BLUETOOTH_SCO, @:}\n" +
		"     [sink 1] Device Port ID: 3; {AUDIO_DEVICE_OUT_SPEAKER, @:}\n" +
		"  1. Port ID: 1; I/O handle: 13; IOProfile name:primary output; Latency: 20\n"
	got, err := ParseDumpDevices([]byte(dump))
	require.NoError(t, err)
	require.Equal(t, map[int32]DumpDevice{
		40: {ID: 40, LegacyType: "AUDIO_DEVICE_OUT_BLUETOOTH_A2DP", Address: "00:11:22:33:44:55", TypeAddress: "AUDIO_DEVICE_OUT_BLUETOOTH_A2DP, @:00:11:22:33:44:55"},
		41: {ID: 41, TagName: "a\"; b", LegacyType: "AUDIO_DEVICE_OUT_BUS", Address: "bus0_{media}", TypeAddress: "AUDIO_DEVICE_OUT_BUS, @:bus0_{media}"},
		42: {ID: 42, TagName: "Built-In 2 Mic", LegacyType: "AUDIO_DEVICE_IN_2MIC", TypeAddress: "AUDIO_DEVICE_IN_2MIC"},
	}, got)
	require.Equal(t, `{AUDIO_DEVICE_OUT_BLUETOOTH_A2DP, @:00:11:22:33:44:55}`, got[40].String())
	require.Equal(t, `"a"; b"; {AUDIO_DEVICE_OUT_BUS, @:bus0_{media}}`, got[41].String())
	require.Equal(t, `"Built-In 2 Mic"; {AUDIO_DEVICE_IN_2MIC}`, got[42].String())
}

func TestParseDumpDevicesConflict(t *testing.T) {
	dump := "" +
		"  1. Port ID: 5; \"x\"; {AUDIO_DEVICE_OUT_SPEAKER, @:}\n" +
		"  1. Port ID: 5; \"y\"; {AUDIO_DEVICE_OUT_SPEAKER, @:}\n"
	_, err := ParseDumpDevices([]byte(dump))
	require.ErrorContains(t, err, "port 5")
}
