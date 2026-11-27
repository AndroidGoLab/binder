package common

import (
	"strings"
	"testing"
)

// aospAudioDevicePairs lists every row of AOSP getAudioDevicePairs()
// (frameworks/av/media/audioaidlconversion/AidlConversionCppNdk.cpp,
// android17-release), legacy name first.
var aospAudioDevicePairs = []struct {
	name       string
	typ        AudioDeviceType
	connection string
}{
	{"AUDIO_DEVICE_NONE", AudioDeviceTypeNONE, ""},
	{"AUDIO_DEVICE_OUT_EARPIECE", AudioDeviceTypeOutSpeakerEarpiece, ""},
	{"AUDIO_DEVICE_OUT_SPEAKER", AudioDeviceTypeOutSpeaker, ""},
	{"AUDIO_DEVICE_OUT_WIRED_HEADPHONE", AudioDeviceTypeOutHeadphone, AudioDeviceDescriptionConnectionAnalog},
	{"AUDIO_DEVICE_OUT_BLUETOOTH_SCO", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionBtSco},
	{"AUDIO_DEVICE_OUT_BLUETOOTH_SCO_CARKIT", AudioDeviceTypeOutCarkit, AudioDeviceDescriptionConnectionBtSco},
	{"AUDIO_DEVICE_OUT_BLUETOOTH_A2DP_HEADPHONES", AudioDeviceTypeOutHeadphone, AudioDeviceDescriptionConnectionBtA2dp},
	{"AUDIO_DEVICE_OUT_BLUETOOTH_A2DP_SPEAKER", AudioDeviceTypeOutSpeaker, AudioDeviceDescriptionConnectionBtA2dp},
	{"AUDIO_DEVICE_OUT_TELEPHONY_TX", AudioDeviceTypeOutTelephonyTx, ""},
	{"AUDIO_DEVICE_OUT_AUX_LINE", AudioDeviceTypeOutLineAux, ""},
	{"AUDIO_DEVICE_OUT_SPEAKER_SAFE", AudioDeviceTypeOutSpeakerSafe, ""},
	{"AUDIO_DEVICE_OUT_HEARING_AID", AudioDeviceTypeOutHearingAid, AudioDeviceDescriptionConnectionWireless},
	{"AUDIO_DEVICE_OUT_ECHO_CANCELLER", AudioDeviceTypeOutEchoCanceller, ""},
	{"AUDIO_DEVICE_OUT_BLE_SPEAKER", AudioDeviceTypeOutSpeaker, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_OUT_BLE_BROADCAST", AudioDeviceTypeOutBroadcast, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_OUT_MULTICHANNEL_GROUP", audioDeviceTypeOutMultichannelGroup, AudioDeviceDescriptionConnectionVirtual},
	{"AUDIO_DEVICE_IN_BUILTIN_MIC", AudioDeviceTypeInMicrophone, ""},
	{"AUDIO_DEVICE_IN_BACK_MIC", AudioDeviceTypeInMicrophoneBack, ""},
	{"AUDIO_DEVICE_IN_TELEPHONY_RX", AudioDeviceTypeInTelephonyRx, ""},
	{"AUDIO_DEVICE_IN_TV_TUNER", AudioDeviceTypeInTvTuner, ""},
	{"AUDIO_DEVICE_IN_LOOPBACK", AudioDeviceTypeInLoopback, ""},
	{"AUDIO_DEVICE_IN_BLUETOOTH_BLE", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_IN_ECHO_REFERENCE", AudioDeviceTypeInEchoReference, ""},
	{"AUDIO_DEVICE_IN_BLE_CENTRAL_BROADCAST", audioDeviceTypeInCentralBroadcastDevice, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_IN_DEFAULT", AudioDeviceTypeInDefault, ""},
	{"AUDIO_DEVICE_OUT_DEFAULT", AudioDeviceTypeOutDefault, ""},
	{"AUDIO_DEVICE_IN_WIRED_HEADSET", AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionAnalog},
	{"AUDIO_DEVICE_OUT_WIRED_HEADSET", AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionAnalog},
	{"AUDIO_DEVICE_IN_BLUETOOTH_SCO_HEADSET", AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionBtSco},
	{"AUDIO_DEVICE_OUT_BLUETOOTH_SCO_HEADSET", AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionBtSco},
	{"AUDIO_DEVICE_IN_HDMI", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionHdmi},
	{"AUDIO_DEVICE_OUT_HDMI", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionHdmi},
	{"AUDIO_DEVICE_IN_ANLG_DOCK_HEADSET", AudioDeviceTypeInDock, AudioDeviceDescriptionConnectionAnalog},
	{"AUDIO_DEVICE_OUT_ANLG_DOCK_HEADSET", AudioDeviceTypeOutDock, AudioDeviceDescriptionConnectionAnalog},
	{"AUDIO_DEVICE_IN_DGTL_DOCK_HEADSET", AudioDeviceTypeInDock, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_OUT_DGTL_DOCK_HEADSET", AudioDeviceTypeOutDock, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_IN_USB_ACCESSORY", AudioDeviceTypeInAccessory, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_OUT_USB_ACCESSORY", AudioDeviceTypeOutAccessory, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_IN_USB_DEVICE", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_OUT_USB_DEVICE", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_IN_FM_TUNER", AudioDeviceTypeInFmTuner, ""},
	{"AUDIO_DEVICE_OUT_FM", AudioDeviceTypeOutFm, ""},
	{"AUDIO_DEVICE_IN_LINE", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionAnalog},
	{"AUDIO_DEVICE_OUT_LINE", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionAnalog},
	{"AUDIO_DEVICE_IN_SPDIF", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionSpdif},
	{"AUDIO_DEVICE_OUT_SPDIF", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionSpdif},
	{"AUDIO_DEVICE_IN_BLUETOOTH_A2DP", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionBtA2dp},
	{"AUDIO_DEVICE_OUT_BLUETOOTH_A2DP", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionBtA2dp},
	{"AUDIO_DEVICE_IN_IP", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionIpV4},
	{"AUDIO_DEVICE_OUT_IP", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionIpV4},
	{"AUDIO_DEVICE_IN_BUS", AudioDeviceTypeInBus, ""},
	{"AUDIO_DEVICE_OUT_BUS", AudioDeviceTypeOutBus, ""},
	{"AUDIO_DEVICE_IN_PROXY", AudioDeviceTypeInAfeProxy, AudioDeviceDescriptionConnectionVirtual},
	{"AUDIO_DEVICE_OUT_PROXY", AudioDeviceTypeOutAfeProxy, AudioDeviceDescriptionConnectionVirtual},
	{"AUDIO_DEVICE_IN_USB_HEADSET", AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_OUT_USB_HEADSET", AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionUsb},
	{"AUDIO_DEVICE_IN_HDMI_ARC", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionHdmiArc},
	{"AUDIO_DEVICE_OUT_HDMI_ARC", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionHdmiArc},
	{"AUDIO_DEVICE_IN_HDMI_EARC", AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionHdmiEarc},
	{"AUDIO_DEVICE_OUT_HDMI_EARC", AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionHdmiEarc},
	{"AUDIO_DEVICE_IN_BLE_HEADSET", AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_OUT_BLE_HEADSET", AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_IN_BLE_HEARING_AID", audioDeviceTypeInHearingAid, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_OUT_BLE_HEARING_AID", AudioDeviceTypeOutHearingAid, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_IN_REMOTE_SUBMIX", AudioDeviceTypeInSubmix, AudioDeviceDescriptionConnectionVirtual},
	{"AUDIO_DEVICE_OUT_REMOTE_SUBMIX", AudioDeviceTypeOutSubmix, AudioDeviceDescriptionConnectionVirtual},
	{"AUDIO_DEVICE_IN_BLE_CENTRAL", audioDeviceTypeInCentralDevice, AudioDeviceDescriptionConnectionBtLe},
	{"AUDIO_DEVICE_OUT_BLE_CENTRAL", audioDeviceTypeOutCentralDevice, AudioDeviceDescriptionConnectionBtLe},
}

func TestAudioDeviceDescriptionLegacyName(t *testing.T) {
	for _, row := range aospAudioDevicePairs {
		d := AudioDeviceDescription{Type: row.typ, Connection: row.connection}
		got, ok := d.LegacyName()
		if !ok || got != row.name {
			t.Errorf("%+v: got %q,%v want %q", d, got, ok, row.name)
		}
	}
	if n, want := len(legacyAudioDeviceNames), len(aospAudioDevicePairs); n != want {
		t.Errorf("table has %d rows, AOSP getAudioDevicePairs has %d", n, want)
	}
	if n := len(aospAudioDevicePairs); n != 68 {
		t.Errorf("pinned AOSP rows = %d, want 68", n)
	}
	for _, d := range []AudioDeviceDescription{
		{Type: AudioDeviceTypeInMicrophone, Connection: AudioDeviceDescriptionConnectionUsb},
		{Type: AudioDeviceType(99)},
		{Connection: AudioDeviceDescriptionConnectionUsb},
	} {
		if got, ok := d.LegacyName(); ok || got != "" {
			t.Errorf("%+v: unmapped description returned %q,%v", d, got, ok)
		}
	}
}

func TestAudioDeviceAddressLegacyString(t *testing.T) {
	cases := []struct {
		addr AudioDeviceAddress
		want string
		ok   bool
	}{
		{AudioDeviceAddress{}, "", true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagId, Id: "bottom"}, "bottom", true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagId, Id: strings.Repeat("a", 31)}, strings.Repeat("a", 31), true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagId, Id: strings.Repeat("a", 32)}, "", false},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagAlsa, Alsa: []int32{1, 0}}, "card=1;device=0", true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagAlsa, Alsa: []int32{1}}, "", false},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagMac, Mac: []byte{0x0a, 0x1b, 0x2c, 0x3d, 0x4e, 0x5f}}, "0A:1B:2C:3D:4E:5F", true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagMac, Mac: []byte{0xFD, 0xFF, 0xFF, 0xFF, 0x4e, 0x5f}}, "XX:XX:XX:XX:4E:5F", true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagMac, Mac: []byte{1, 2, 3}}, "", false},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagIpv4, Ipv4: []byte{192, 168, 0, 1}}, "192.168.0.1", true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagIpv4, Ipv4: []byte{1, 2, 3}}, "", false},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagIpv6, Ipv6: []int32{0x2001, 0xdb8, 0, 0, 0, 0, 0, 1}}, "2001:0DB8:0000:0000:0000:0000:0000:0001", true},
		{AudioDeviceAddress{Tag: AudioDeviceAddressTagIpv6, Ipv6: []int32{1}}, "", false},
	}
	for _, c := range cases {
		got, ok := c.addr.LegacyString()
		if got != c.want || ok != c.ok {
			t.Errorf("%+v: got %q,%v want %q,%v", c.addr, got, ok, c.want, c.ok)
		}
	}
}
