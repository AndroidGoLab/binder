package parcel

import (
	"errors"
	"fmt"
)

// maxParcelableDepth limits how deeply nested parcelable types can be
// unmarshalled. Prevents stack overflow from malicious or cyclic data.
const maxParcelableDepth = 32

// Parcel is a container for serialized Binder IPC data.
// Data is 4-byte aligned, little-endian.
//
// Parcel is not safe for concurrent use. Callers must synchronize access externally.
type Parcel struct {
	wireFeatures           WireFeatures
	displayInfoWireProfile DisplayInfoWireProfile
	binderContext          BinderSerializationContext
	binderLeases           []*sharedBinderLease
	targetAPILevel         int
	data                   []byte
	pos                    int      // current read position
	objects                []uint64 // offsets of flat_binder_objects
	parcelableDepth        int      // current nesting depth for parcelable unmarshal
	readLimit              int      // when > 0, Len() returns min(len(data), readLimit)
	interfaceTokenEnd      int      // end of a token written at byte zero, or zero if absent
	receivedFDs            map[int]fdReceipt
	fdDecode               fdDecodeJournal
	squash                 parcelSquash
}

// SetTargetAPILevel sets the target Android API level; zero means unknown.
func (p *Parcel) SetTargetAPILevel(level int) {
	p.targetAPILevel = level
}

// TargetAPILevel returns the target Android API level, or zero if unknown.
func (p *Parcel) TargetAPILevel() int {
	return p.targetAPILevel
}

// New creates a new empty Parcel.
func New() *Parcel {
	return &Parcel{}
}

// FromBytes creates a Parcel from existing serialized data.
func FromBytes(
	data []byte,
) *Parcel {
	return &Parcel{data: data}
}

// FromBytesWithObjects creates a Parcel from existing serialized data
// and a pre-built objects offset array. Used by HIDL HwParcel to pass
// scatter-gather buffer objects alongside inline data.
func FromBytesWithObjects(
	data []byte,
	objects []uint64,
) *Parcel {
	return &Parcel{data: data, objects: objects}
}

// Data returns the internal byte slice. Callers must not modify it.
func (p *Parcel) Data() []byte {
	return p.data
}

// Objects returns the offsets of flat_binder_objects.
func (p *Parcel) Objects() []uint64 {
	return p.objects
}

// HasTransferMetadata reports whether the parcel carries object or received FD
// offsets that a bytes-only transport cannot preserve.
//
// Example: reject a file descriptor before encoding a TCP request.
func (p *Parcel) HasTransferMetadata() bool {
	return len(p.objects) != 0 || len(p.receivedFDs) != 0
}

// Len returns the effective length of the data buffer. When a read
// limit is set (via SetReadLimit), returns the limit instead of the
// full buffer length, causing all read operations to stop at the limit.
func (p *Parcel) Len() int {
	if p.readLimit > 0 && p.readLimit < len(p.data) {
		return p.readLimit
	}
	return len(p.data)
}

// SetReadLimit restricts reads to the first n bytes of the buffer.
// Pass 0 to remove the limit. This is used by array deserialization
// on API 36+ to enforce per-element size boundaries.
func (p *Parcel) SetReadLimit(n int) {
	p.readLimit = n
}

// ReadLimit returns the current read limit, or 0 if no limit is set.
func (p *Parcel) ReadLimit() int {
	return p.readLimit
}

// Position returns the current read position.
func (p *Parcel) Position() int {
	return p.pos
}

// SetPosition sets the current read position, clamping to [0, len(data)].
// Non-aligned positions are allowed; read operations align internally.
func (p *Parcel) SetPosition(
	pos int,
) {
	switch {
	case pos < 0:
		p.pos = 0
	case pos > len(p.data):
		p.pos = len(p.data)
	default:
		p.pos = pos
	}
}

// Recycle resets the parcel for reuse.
// Allocates fresh slices instead of reusing the old backing arrays
// to prevent aliased mutation: callers that retained a reference to
// Data() or Objects() before Recycle must not observe writes from
// subsequent parcel operations. This trades pooling efficiency for
// correctness.
//
// Example: release a request parcel after a transaction.
func (p *Parcel) Recycle() error {
	err := errors.Join(p.rollbackFDActionsSince(0), p.Close())
	p.fdDecode = fdDecodeJournal{epoch: p.fdDecode.epoch + 1, nextScope: p.fdDecode.nextScope}
	for _, lease := range p.binderLeases {
		lease.release()
	}
	p.binderLeases = nil
	p.binderContext = nil
	p.wireFeatures = nil
	p.displayInfoWireProfile = DisplayInfoWireProfileUnknown
	p.data = nil
	p.pos = 0
	p.readLimit = 0
	p.objects = nil
	p.interfaceTokenEnd = 0
	p.targetAPILevel = 0
	p.receivedFDs = nil
	p.squash = parcelSquash{}
	return err
}

// grow ensures capacity and returns a slice of n bytes for writing.
// Padding bytes are zero-filled.
func (p *Parcel) grow(
	n int,
) []byte {
	aligned := (n + 3) &^ 3
	start := len(p.data)
	needed := start + aligned

	if cap(p.data) < needed {
		// Grow by 50% (not 100%) to reduce memory waste for large parcels.
		newData := make([]byte, needed, needed+needed/2)
		copy(newData, p.data)
		p.data = newData
	} else {
		p.data = p.data[:needed]
		// Zero-fill the newly exposed region (including padding).
		for i := start; i < needed; i++ {
			p.data[i] = 0
		}
	}

	return p.data[start : start+n]
}

// read returns n bytes from the current position, advancing it with 4-byte alignment.
//
// Example: a three-byte read needs four bytes inside an active extent.
func (p *Parcel) read(
	n int,
) ([]byte, error) {
	if n < 0 || p.pos < 0 {
		return nil, fmt.Errorf(
			"parcel: invalid read: n=%d, pos=%d", n, p.pos,
		)
	}
	end := p.Len()
	if p.pos > end || n > (end-p.pos)&^3 {
		return nil, fmt.Errorf(
			"parcel: read beyond end: %d bytes with alignment at offset %d, extent %d",
			n,
			p.pos,
			end,
		)
	}

	aligned := (n + 3) &^ 3
	out := p.data[p.pos : p.pos+n]
	p.pos += aligned
	return out, nil
}

// Read reads n bytes from the parcel at the current position, advancing
// past n bytes (4-byte aligned). This is the exported form of the
// internal read method, used by packages that need raw byte access
// (e.g. HIDL HwParcel response parsing).
func (p *Parcel) Read(
	n int,
) ([]byte, error) {
	return p.read(n)
}
