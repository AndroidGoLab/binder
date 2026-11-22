package nl80211

import (
	"fmt"
	"math"

	"github.com/AndroidGoLab/binder/parcel"
)

// scannerParcelablePresent is the only accepted native parcelable marker in wificond.
//
// Example: each element of SingleScanSettings.ChannelSettings starts with this word.
const scannerParcelablePresent int32 = 1

// SingleScanSettings is the un-sized native request defined by wificond/scanning/single_scan_settings.cpp.
//
// Example: request a high-accuracy scan of selected channels with optional vendor IEs.
type SingleScanSettings struct {
	ScanType        int32
	Enable6GhzRnr   bool
	ChannelSettings []ChannelSettings
	HiddenNetworks  []HiddenNetwork
	VendorIes       []byte
}

// MarshalParcel writes the native settings body without an outer presence marker or size.
//
// Example: Scan supplies the required presence marker before calling this method.
func (s *SingleScanSettings) MarshalParcel(p *parcel.Parcel) error {
	if err := validateScanType(s.ScanType); err != nil {
		return err
	}
	p.WriteInt32(s.ScanType)
	p.WriteBool(s.Enable6GhzRnr)
	if err := writeScannerList(p, s.ChannelSettings); err != nil {
		return fmt.Errorf("channel settings: %w", err)
	}
	if err := writeScannerList(p, s.HiddenNetworks); err != nil {
		return fmt.Errorf("hidden networks: %w", err)
	}
	return writeScannerByteVector(p, s.VendorIes)
}

// UnmarshalParcel reads the native settings body and replaces the receiver on success.
//
// Example: a null Java typed list and an empty typed list both decode as no elements.
func (s *SingleScanSettings) UnmarshalParcel(p *parcel.Parcel) error {
	var out SingleScanSettings
	var err error
	if out.ScanType, err = p.ReadInt32(); err != nil {
		return err
	}
	if err := validateScanType(out.ScanType); err != nil {
		return err
	}
	if out.Enable6GhzRnr, err = p.ReadBool(); err != nil {
		return err
	}
	if out.ChannelSettings, err = readScannerList[ChannelSettings](p, 8); err != nil {
		return fmt.Errorf("channel settings: %w", err)
	}
	if out.HiddenNetworks, err = readScannerList[HiddenNetwork](p, 8); err != nil {
		return fmt.Errorf("hidden networks: %w", err)
	}
	if out.VendorIes, err = readScannerByteVector(p); err != nil {
		return fmt.Errorf("vendor IEs: %w", err)
	}
	*s = out
	return nil
}

// validateScanType enforces the three scan types accepted by SingleScanSettings::isValidScanType.
//
// Example: the IWifiScannerImpl default sentinel (-1) is not a valid request type.
func validateScanType(value int32) error {
	switch value {
	case 0, 1, 2: // Low span, low power, high accuracy, in AIDL order.
		return nil
	default:
		return fmt.Errorf("invalid scan type %d", value)
	}
}

// scannerListElement constrains native nested bodies to pointers into their value slices.
//
// Example: pass a *PnoNetwork without copying its nested vectors.
type scannerListElement[T any] interface {
	*T

	// MarshalParcel writes one native body without a presence marker.
	//
	// Example: encode a ChannelSettings frequency after the list marker.
	MarshalParcel(*parcel.Parcel) error

	// UnmarshalParcel reads one native body without a presence marker.
	//
	// Example: fill a HiddenNetwork value after validating the marker.
	UnmarshalParcel(*parcel.Parcel) error
}

// writeRequiredScannerSettings writes the required envelope of an input argument.
//
// Example: a nil settings pointer fails rather than sending a Java null marker.
func writeRequiredScannerSettings[T any, PT scannerListElement[T]](
	p *parcel.Parcel,
	value PT,
) error {
	if value == nil {
		return fmt.Errorf("scanner settings are required")
	}
	p.WriteInt32(scannerParcelablePresent)
	return value.MarshalParcel(p)
}

// readRequiredScannerSettings parses the required envelope of an input argument.
//
// Example: a Scan request cannot be dispatched after a missing settings marker or body.
func readRequiredScannerSettings[T any, PT scannerListElement[T]](p *parcel.Parcel) (*T, error) {
	if err := readScannerPresence(p); err != nil {
		return nil, err
	}
	value := new(T)
	if err := PT(value).UnmarshalParcel(p); err != nil {
		return nil, err
	}
	return value, nil
}

// writeScannerList emits the native vector count and required markers.
//
// Example: nil and empty slices both produce a zero count.
func writeScannerList[T any, PT scannerListElement[T]](
	p *parcel.Parcel,
	values []T,
) error {
	if len(values) > math.MaxInt32 {
		return fmt.Errorf("too many elements: %d", len(values))
	}
	p.WriteInt32(int32(len(values)))
	for i := range values {
		p.WriteInt32(scannerParcelablePresent)
		if err := PT(&values[i]).MarshalParcel(p); err != nil {
			return fmt.Errorf("element %d: %w", i, err)
		}
	}
	return nil
}

// readScannerList decodes required native elements, bounding the count before allocation.
//
// Example: the Java null-list marker (-1) maps to the empty native vector.
func readScannerList[T any, PT scannerListElement[T]](
	p *parcel.Parcel,
	minElementBytes int,
) ([]T, error) {
	count, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	switch {
	case count == -1 || count == 0:
		return nil, nil
	case count < -1 || int(count) > (p.Len()-p.Position())/minElementBytes:
		return nil, fmt.Errorf("invalid scanner vector length %d", count)
	}
	values := make([]T, count)
	for i := range values {
		if err := readScannerPresence(p); err != nil {
			return nil, fmt.Errorf("element %d: %w", i, err)
		}
		if err := PT(&values[i]).UnmarshalParcel(p); err != nil {
			return nil, fmt.Errorf("element %d: %w", i, err)
		}
	}
	return values, nil
}

// readScannerPresence requires the exact marker used by Android Parcel::readParcelable.
//
// Example: neither the null marker nor a different nonzero marker dispatches a request.
func readScannerPresence(p *parcel.Parcel) error {
	marker, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if marker != scannerParcelablePresent {
		return fmt.Errorf("invalid scanner parcelable presence marker %d", marker)
	}
	return nil
}

// writeScannerByteVector writes a native signed count and Android-aligned bytes.
//
// Example: a nil vendor IE slice emits length zero.
func writeScannerByteVector(
	p *parcel.Parcel,
	data []byte,
) error {
	if len(data) > math.MaxInt32 {
		return fmt.Errorf("scanner byte vector too long: %d", len(data))
	}
	p.WriteInt32(int32(len(data)))
	p.WriteRawBytes(data)
	return nil
}

// readScannerByteVector reads a padded native byte vector and rejects Java null.
//
// Example: SSID bytes are retained without their alignment padding.
func readScannerByteVector(p *parcel.Parcel) ([]byte, error) {
	data, err := p.ReadByteArray()
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("native scanner byte vector must not be null")
	}
	return data, nil
}
