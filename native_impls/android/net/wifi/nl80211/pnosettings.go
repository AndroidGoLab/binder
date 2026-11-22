package nl80211

import (
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// PnoSettings is the un-sized native request defined by wificond/scanning/pno_settings.cpp.
//
// Example: request preferred-network offload with per-band RSSI thresholds.
type PnoSettings struct {
	IntervalMs             int64
	Min2gRssi              int32
	Min5gRssi              int32
	Min6gRssi              int32
	ScanIterations         uint32
	ScanIntervalMultiplier uint32
	PnoNetworks            []PnoNetwork
}

// MarshalParcel writes the native interval, thresholds, scan controls, and networks.
//
// Example: StartPnoScan supplies the required presence marker before this body.
func (s *PnoSettings) MarshalParcel(p *parcel.Parcel) error {
	p.WriteInt64(s.IntervalMs)
	p.WriteInt32(s.Min2gRssi)
	p.WriteInt32(s.Min5gRssi)
	p.WriteInt32(s.Min6gRssi)
	p.WriteUint32(s.ScanIterations)
	p.WriteUint32(s.ScanIntervalMultiplier)
	return writeScannerList(p, s.PnoNetworks)
}

// UnmarshalParcel decodes the native settings body and replaces the receiver on success.
//
// Example: a scan interval larger than one word retains its high bits.
func (s *PnoSettings) UnmarshalParcel(p *parcel.Parcel) error {
	var out PnoSettings
	var err error
	if out.IntervalMs, err = p.ReadInt64(); err != nil {
		return err
	}
	if out.Min2gRssi, err = p.ReadInt32(); err != nil {
		return err
	}
	if out.Min5gRssi, err = p.ReadInt32(); err != nil {
		return err
	}
	if out.Min6gRssi, err = p.ReadInt32(); err != nil {
		return err
	}
	if out.ScanIterations, err = p.ReadUint32(); err != nil {
		return err
	}
	if out.ScanIntervalMultiplier, err = p.ReadUint32(); err != nil {
		return err
	}
	if out.PnoNetworks, err = readScannerList[PnoNetwork](p, 16); err != nil {
		return fmt.Errorf("PNO networks: %w", err)
	}
	*s = out
	return nil
}
