package nl80211

import (
	"fmt"
	"math"

	"github.com/AndroidGoLab/binder/parcel"
)

// PnoNetwork is the native network body in wificond/scanning/pno_network.cpp.
//
// Example: prefer a hidden SSID on a list of integer MHz frequencies.
type PnoNetwork struct {
	IsHidden    bool
	Ssid        []byte
	Frequencies []int32
}

// MarshalParcel writes the hidden flag, padded SSID vector, and native int32 frequencies.
//
// Example: an empty frequency vector encodes count zero, not a null sentinel.
func (s *PnoNetwork) MarshalParcel(p *parcel.Parcel) error {
	p.WriteBool(s.IsHidden)
	if err := writeScannerByteVector(p, s.Ssid); err != nil {
		return err
	}
	if len(s.Frequencies) > math.MaxInt32 {
		return fmt.Errorf("too many PNO frequencies: %d", len(s.Frequencies))
	}
	p.WriteRequiredIntArray(s.Frequencies)
	return nil
}

// UnmarshalParcel reads the network body and replaces the receiver on success.
//
// Example: an incomplete frequency array does not produce a partial network.
func (s *PnoNetwork) UnmarshalParcel(p *parcel.Parcel) error {
	var out PnoNetwork
	var err error
	if out.IsHidden, err = p.ReadBool(); err != nil {
		return err
	}
	if out.Ssid, err = readScannerByteVector(p); err != nil {
		return err
	}
	if out.Frequencies, err = p.ReadRequiredIntArray(); err != nil {
		return err
	}
	*s = out
	return nil
}
