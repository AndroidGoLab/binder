package parcel

import (
	"errors"
	"fmt"
)

// HolderStability is the stability of the declaring AIDL parcelable.
//
// Example: VendorParameter uses HolderVINTF.
type HolderStability int32

const (
	// HolderLocal is the stability of a parcelable without @VintfStability.
	//
	// Example: a framework-private holder uses HolderLocal.
	HolderLocal HolderStability = 0
	// HolderVINTF is the stability of a parcelable with @VintfStability.
	//
	// Example: an audio vendor extension uses HolderVINTF.
	HolderVINTF HolderStability = 1
)

var (
	// ErrHolderStability identifies a mismatch with the declaring parcelable.
	//
	// Example: a local holder cannot be read as a VINTF holder.
	ErrHolderStability = errors.New("parcelable holder stability mismatch")
	// ErrHolderSize identifies a malformed or out-of-envelope payload size.
	//
	// Example: a holder cannot consume bytes from the next parcelable.
	ErrHolderSize = errors.New("invalid parcelable holder size")
)

// ParcelableHolder supports empty extensions and records discarded payloads.
//
// Example: reading a vendor extension leaves following fields readable.
type ParcelableHolder struct {
	discarded bool
}

// WriteTo writes an empty extension, refusing to replace a discarded payload.
//
// Example: a fresh HolderVINTF writes stability followed by a zero payload size.
func (h ParcelableHolder) WriteTo(
	p *Parcel,
	stability HolderStability,
) error {
	if h.discarded {
		return fmt.Errorf("cannot re-encode discarded ParcelableHolder payload: %w", ErrIncompleteCodec)
	}
	p.WriteInt32(int32(stability))
	p.WriteInt32(0)
	return nil
}

// ReadFrom reads an empty extension or skips a bounded unsupported payload.
// Parcel object custody remains with p.
//
// Example: a non-empty holder can be skipped before reading a following bool.
func (h *ParcelableHolder) ReadFrom(
	p *Parcel,
	stability HolderStability,
	end int,
) error {
	limit := min(end, p.Len())
	if limit-p.Position() < 8 {
		return fmt.Errorf("holder header exceeds enclosing parcelable: %w", ErrHolderSize)
	}
	actual, err := p.ReadInt32()
	if err != nil {
		return fmt.Errorf("read holder stability: %w", err)
	}
	if HolderStability(actual) != stability {
		return fmt.Errorf("holder stability %d, want %d: %w", actual, stability, ErrHolderStability)
	}
	size, err := p.ReadInt32()
	if err != nil {
		return fmt.Errorf("read holder size: %w", err)
	}
	if size < 0 || size%4 != 0 || int(size) > limit-p.Position() {
		return fmt.Errorf("holder payload size %d exceeds valid range: %w", size, ErrHolderSize)
	}
	p.SetPosition(p.Position() + int(size))
	h.discarded = size != 0
	return nil
}
