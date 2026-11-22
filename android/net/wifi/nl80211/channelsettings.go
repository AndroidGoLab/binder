package nl80211

import "github.com/AndroidGoLab/binder/parcel"

// ChannelSettings is the native channel body in wificond/scanning/channel_settings.cpp.
//
// Example: Frequency 2412 selects a channel at 2412 MHz.
type ChannelSettings struct {
	Frequency int32
}

// MarshalParcel writes the signed frequency in MHz.
//
// Example: a channel list supplies its own presence marker before this frequency.
func (s *ChannelSettings) MarshalParcel(p *parcel.Parcel) error {
	p.WriteInt32(s.Frequency)
	return nil
}

// UnmarshalParcel reads the signed frequency in MHz.
//
// Example: preserve 5975 as a channel frequency, not a byte vector.
func (s *ChannelSettings) UnmarshalParcel(p *parcel.Parcel) error {
	frequency, err := p.ReadInt32()
	if err != nil {
		return err
	}
	s.Frequency = frequency
	return nil
}
