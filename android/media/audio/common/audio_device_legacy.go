package common

import (
	"fmt"
	"strings"
)

// Hand-written; copied into android/media/audio/common by the generator
// from native_impls/.

// AudioDeviceType values newer than the vendored AIDL snapshot
// (system/hardware/interfaces media/aidl AudioDeviceType.aidl, android17-release).
// TODO: refresh vendored system-hardware-interfaces AudioDeviceType AIDL.
// TODO: replace with generated constants once the vendored AIDL includes them.
const (
	audioDeviceTypeInHearingAid             AudioDeviceType = 15
	audioDeviceTypeInCentralDevice          AudioDeviceType = 16
	audioDeviceTypeInCentralBroadcastDevice AudioDeviceType = 17
	audioDeviceTypeOutMultichannelGroup     AudioDeviceType = 147
	audioDeviceTypeOutCentralDevice         AudioDeviceType = 148
)

type audioDeviceKey struct {
	Type       AudioDeviceType
	Connection string
}

// legacyAudioDeviceNames mirrors AOSP getAudioDevicePairs()
// (frameworks/av/media/audioaidlconversion/AidlConversionCppNdk.cpp,
// android17-release; a superset of older releases). Names are the
// audio_devices_t strings from system/media audio-hal-enums.h
// AUDIO_DEVICE_LIST_UNIQUE_DEF, i.e. what audio_device_to_string prints
// in dumpsys media.audio_policy.
//
// Upkeep rule: for each new SDK branch, diff getAudioDevicePairs() against
// this table and add the new rows.
var legacyAudioDeviceNames = map[audioDeviceKey]string{
	{AudioDeviceTypeNONE, ""}: "AUDIO_DEVICE_NONE",

	{audioDeviceTypeInCentralBroadcastDevice, AudioDeviceDescriptionConnectionBtLe}: "AUDIO_DEVICE_IN_BLE_CENTRAL_BROADCAST",
	{audioDeviceTypeInHearingAid, AudioDeviceDescriptionConnectionBtLe}:             "AUDIO_DEVICE_IN_BLE_HEARING_AID",
	{AudioDeviceTypeOutHearingAid, AudioDeviceDescriptionConnectionBtLe}:            "AUDIO_DEVICE_OUT_BLE_HEARING_AID",
	{audioDeviceTypeInCentralDevice, AudioDeviceDescriptionConnectionBtLe}:          "AUDIO_DEVICE_IN_BLE_CENTRAL",
	{audioDeviceTypeOutCentralDevice, AudioDeviceDescriptionConnectionBtLe}:         "AUDIO_DEVICE_OUT_BLE_CENTRAL",

	{AudioDeviceTypeOutSpeakerEarpiece, ""}:                                        "AUDIO_DEVICE_OUT_EARPIECE",
	{AudioDeviceTypeOutSpeaker, ""}:                                                "AUDIO_DEVICE_OUT_SPEAKER",
	{AudioDeviceTypeOutHeadphone, AudioDeviceDescriptionConnectionAnalog}:          "AUDIO_DEVICE_OUT_WIRED_HEADPHONE",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionBtSco}:              "AUDIO_DEVICE_OUT_BLUETOOTH_SCO",
	{AudioDeviceTypeOutCarkit, AudioDeviceDescriptionConnectionBtSco}:              "AUDIO_DEVICE_OUT_BLUETOOTH_SCO_CARKIT",
	{AudioDeviceTypeOutHeadphone, AudioDeviceDescriptionConnectionBtA2dp}:          "AUDIO_DEVICE_OUT_BLUETOOTH_A2DP_HEADPHONES",
	{AudioDeviceTypeOutSpeaker, AudioDeviceDescriptionConnectionBtA2dp}:            "AUDIO_DEVICE_OUT_BLUETOOTH_A2DP_SPEAKER",
	{AudioDeviceTypeOutTelephonyTx, ""}:                                            "AUDIO_DEVICE_OUT_TELEPHONY_TX",
	{AudioDeviceTypeOutLineAux, ""}:                                                "AUDIO_DEVICE_OUT_AUX_LINE",
	{AudioDeviceTypeOutSpeakerSafe, ""}:                                            "AUDIO_DEVICE_OUT_SPEAKER_SAFE",
	{AudioDeviceTypeOutHearingAid, AudioDeviceDescriptionConnectionWireless}:       "AUDIO_DEVICE_OUT_HEARING_AID",
	{AudioDeviceTypeOutEchoCanceller, ""}:                                          "AUDIO_DEVICE_OUT_ECHO_CANCELLER",
	{AudioDeviceTypeOutSpeaker, AudioDeviceDescriptionConnectionBtLe}:              "AUDIO_DEVICE_OUT_BLE_SPEAKER",
	{AudioDeviceTypeOutBroadcast, AudioDeviceDescriptionConnectionBtLe}:            "AUDIO_DEVICE_OUT_BLE_BROADCAST",
	{audioDeviceTypeOutMultichannelGroup, AudioDeviceDescriptionConnectionVirtual}: "AUDIO_DEVICE_OUT_MULTICHANNEL_GROUP",

	{AudioDeviceTypeInMicrophone, ""}:                               "AUDIO_DEVICE_IN_BUILTIN_MIC",
	{AudioDeviceTypeInMicrophoneBack, ""}:                           "AUDIO_DEVICE_IN_BACK_MIC",
	{AudioDeviceTypeInTelephonyRx, ""}:                              "AUDIO_DEVICE_IN_TELEPHONY_RX",
	{AudioDeviceTypeInTvTuner, ""}:                                  "AUDIO_DEVICE_IN_TV_TUNER",
	{AudioDeviceTypeInLoopback, ""}:                                 "AUDIO_DEVICE_IN_LOOPBACK",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionBtLe}: "AUDIO_DEVICE_IN_BLUETOOTH_BLE",
	{AudioDeviceTypeInEchoReference, ""}:                            "AUDIO_DEVICE_IN_ECHO_REFERENCE",

	// append_AudioDeviceDescription pairs (input, output).
	{AudioDeviceTypeInDefault, ""}:                                        "AUDIO_DEVICE_IN_DEFAULT",
	{AudioDeviceTypeOutDefault, ""}:                                       "AUDIO_DEVICE_OUT_DEFAULT",
	{AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionAnalog}:    "AUDIO_DEVICE_IN_WIRED_HEADSET",
	{AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionAnalog}:   "AUDIO_DEVICE_OUT_WIRED_HEADSET",
	{AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionBtSco}:     "AUDIO_DEVICE_IN_BLUETOOTH_SCO_HEADSET",
	{AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionBtSco}:    "AUDIO_DEVICE_OUT_BLUETOOTH_SCO_HEADSET",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionHdmi}:       "AUDIO_DEVICE_IN_HDMI",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionHdmi}:      "AUDIO_DEVICE_OUT_HDMI",
	{AudioDeviceTypeInDock, AudioDeviceDescriptionConnectionAnalog}:       "AUDIO_DEVICE_IN_ANLG_DOCK_HEADSET",
	{AudioDeviceTypeOutDock, AudioDeviceDescriptionConnectionAnalog}:      "AUDIO_DEVICE_OUT_ANLG_DOCK_HEADSET",
	{AudioDeviceTypeInDock, AudioDeviceDescriptionConnectionUsb}:          "AUDIO_DEVICE_IN_DGTL_DOCK_HEADSET",
	{AudioDeviceTypeOutDock, AudioDeviceDescriptionConnectionUsb}:         "AUDIO_DEVICE_OUT_DGTL_DOCK_HEADSET",
	{AudioDeviceTypeInAccessory, AudioDeviceDescriptionConnectionUsb}:     "AUDIO_DEVICE_IN_USB_ACCESSORY",
	{AudioDeviceTypeOutAccessory, AudioDeviceDescriptionConnectionUsb}:    "AUDIO_DEVICE_OUT_USB_ACCESSORY",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionUsb}:        "AUDIO_DEVICE_IN_USB_DEVICE",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionUsb}:       "AUDIO_DEVICE_OUT_USB_DEVICE",
	{AudioDeviceTypeInFmTuner, ""}:                                        "AUDIO_DEVICE_IN_FM_TUNER",
	{AudioDeviceTypeOutFm, ""}:                                            "AUDIO_DEVICE_OUT_FM",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionAnalog}:     "AUDIO_DEVICE_IN_LINE",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionAnalog}:    "AUDIO_DEVICE_OUT_LINE",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionSpdif}:      "AUDIO_DEVICE_IN_SPDIF",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionSpdif}:     "AUDIO_DEVICE_OUT_SPDIF",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionBtA2dp}:     "AUDIO_DEVICE_IN_BLUETOOTH_A2DP",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionBtA2dp}:    "AUDIO_DEVICE_OUT_BLUETOOTH_A2DP",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionIpV4}:       "AUDIO_DEVICE_IN_IP",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionIpV4}:      "AUDIO_DEVICE_OUT_IP",
	{AudioDeviceTypeInBus, ""}:                                            "AUDIO_DEVICE_IN_BUS",
	{AudioDeviceTypeOutBus, ""}:                                           "AUDIO_DEVICE_OUT_BUS",
	{AudioDeviceTypeInAfeProxy, AudioDeviceDescriptionConnectionVirtual}:  "AUDIO_DEVICE_IN_PROXY",
	{AudioDeviceTypeOutAfeProxy, AudioDeviceDescriptionConnectionVirtual}: "AUDIO_DEVICE_OUT_PROXY",
	{AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionUsb}:       "AUDIO_DEVICE_IN_USB_HEADSET",
	{AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionUsb}:      "AUDIO_DEVICE_OUT_USB_HEADSET",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionHdmiArc}:    "AUDIO_DEVICE_IN_HDMI_ARC",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionHdmiArc}:   "AUDIO_DEVICE_OUT_HDMI_ARC",
	{AudioDeviceTypeInDevice, AudioDeviceDescriptionConnectionHdmiEarc}:   "AUDIO_DEVICE_IN_HDMI_EARC",
	{AudioDeviceTypeOutDevice, AudioDeviceDescriptionConnectionHdmiEarc}:  "AUDIO_DEVICE_OUT_HDMI_EARC",
	{AudioDeviceTypeInHeadset, AudioDeviceDescriptionConnectionBtLe}:      "AUDIO_DEVICE_IN_BLE_HEADSET",
	{AudioDeviceTypeOutHeadset, AudioDeviceDescriptionConnectionBtLe}:     "AUDIO_DEVICE_OUT_BLE_HEADSET",
	{AudioDeviceTypeInSubmix, AudioDeviceDescriptionConnectionVirtual}:    "AUDIO_DEVICE_IN_REMOTE_SUBMIX",
	{AudioDeviceTypeOutSubmix, AudioDeviceDescriptionConnectionVirtual}:   "AUDIO_DEVICE_OUT_REMOTE_SUBMIX",
}

// LegacyName returns the audio-hal-enums.h audio_devices_t name (for example
// "AUDIO_DEVICE_IN_BUILTIN_MIC") that AOSP aidl2legacy conversion maps this
// description to, as printed by dumpsys media.audio_policy. The bool is
// false when AOSP has no legacy mapping for the description.
func (d AudioDeviceDescription) LegacyName() (string, bool) {
	name, ok := legacyAudioDeviceNames[audioDeviceKey{d.Type, d.Connection}]
	return name, ok
}

// btAnonPrefix marks a Bluetooth MAC address anonymized by the framework.
var btAnonPrefix = [4]byte{0xFD, 0xFF, 0xFF, 0xFF}

// audioDeviceMaxAddressLen is AUDIO_DEVICE_MAX_ADDRESS_LEN (including NUL).
const audioDeviceMaxAddressLen = 32

// LegacyString formats the address as AOSP aidl2legacy_AudioDevice_audio_device
// does for the legacy address string (for example "card=1;device=0" or
// "bottom"). The bool is false when AOSP rejects the address with BAD_VALUE:
// a payload of the wrong length for its tag, or an id longer than 31 bytes.
//
// Bluetooth MACs whose first four bytes are FD:FF:FF:FF (framework
// anonymization for callers without BLUETOOTH_CONNECT) are rendered as
// "XX:XX:XX:XX:<b4>:<b5>", as AOSP does; such a string identifies the device
// only by its last two bytes and may differ from what a privileged dumpsys
// shows for the same device.
func (a AudioDeviceAddress) LegacyString() (string, bool) {
	switch a.Tag {
	case AudioDeviceAddressTagId:
		if len(a.Id) >= audioDeviceMaxAddressLen {
			return "", false
		}
		return a.Id, true
	case AudioDeviceAddressTagMac:
		m := a.Mac
		if len(m) != 6 {
			return "", false
		}
		if [4]byte(m[:4]) == btAnonPrefix {
			return fmt.Sprintf("XX:XX:XX:XX:%02X:%02X", m[4], m[5]), true
		}
		return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", m[0], m[1], m[2], m[3], m[4], m[5]), true
	case AudioDeviceAddressTagIpv4:
		ip := a.Ipv4
		if len(ip) != 4 {
			return "", false
		}
		return fmt.Sprintf("%d.%d.%d.%d", ip[0], ip[1], ip[2], ip[3]), true
	case AudioDeviceAddressTagIpv6:
		if len(a.Ipv6) != 8 {
			return "", false
		}
		parts := make([]string, 8)
		for i, v := range a.Ipv6 {
			parts[i] = fmt.Sprintf("%04X", uint32(v))
		}
		return strings.Join(parts, ":"), true
	case AudioDeviceAddressTagAlsa:
		if len(a.Alsa) != 2 {
			return "", false
		}
		return fmt.Sprintf("card=%d;device=%d", a.Alsa[0], a.Alsa[1]), true
	default:
		return "", false
	}
}
