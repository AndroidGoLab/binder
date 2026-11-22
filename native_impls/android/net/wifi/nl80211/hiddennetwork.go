package nl80211

import "github.com/AndroidGoLab/binder/parcel"

// HiddenNetwork is the native SSID body in wificond/scanning/hidden_network.cpp.
//
// Example: encode an SSID containing zero or other non-text bytes.
type HiddenNetwork struct {
	Ssid []byte
}

// MarshalParcel writes the non-null, padded SSID byte vector.
//
// Example: a three-byte SSID occupies one count word and one padded word.
func (s *HiddenNetwork) MarshalParcel(p *parcel.Parcel) error {
	return writeScannerByteVector(p, s.Ssid)
}

// UnmarshalParcel reads the non-null SSID byte vector.
//
// Example: an encoded zero length decodes as an empty SSID.
func (s *HiddenNetwork) UnmarshalParcel(p *parcel.Parcel) error {
	ssid, err := readScannerByteVector(p)
	if err != nil {
		return err
	}
	s.Ssid = ssid
	return nil
}
