package parcel

import (
	"context"
	"fmt"
	"math"
)

const (
	// maxListCount is the maximum number of items allowed when reading a typed
	// list from a parcel. This guards against OOM from malicious or corrupted
	// parcels while allowing legitimate large lists.
	maxListCount = 1_000_000
)

// Java Parcel.writeValue type tags.
const (
	ValNull              int32 = -1
	ValString            int32 = 0
	ValInteger           int32 = 1
	ValMap               int32 = 2
	ValBundle            int32 = 3
	ValParcelable        int32 = 4
	ValShort             int32 = 5
	ValLong              int32 = 6
	ValFloat             int32 = 7
	ValDouble            int32 = 8
	ValBoolean           int32 = 9
	ValCharSequence      int32 = 10
	ValList              int32 = 11
	ValSparseArray       int32 = 12
	ValByteArray         int32 = 13
	ValStringArray       int32 = 14
	ValIBinder           int32 = 15
	ValParcelableArray   int32 = 16
	ValObjectArray       int32 = 17
	ValIntArray          int32 = 18
	ValLongArray         int32 = 19
	ValByte              int32 = 20
	ValSerializable      int32 = 21
	ValBooleanArray      int32 = 23
	ValCharSequenceArr   int32 = 24
	ValPersistableBundle int32 = 25
	ValSize              int32 = 26
	ValSizeF             int32 = 27
	ValDoubleArray       int32 = 28
	ValChar              int32 = 29
	ValShortArray        int32 = 30
	ValCharArray         int32 = 31
	ValFloatArray        int32 = 32
)

// isLengthPrefixed returns true if the given writeValue type tag uses a
// length prefix (int32 byte count) after the type tag, matching Java's
// Parcel.isLengthPrefixed().
func isLengthPrefixed(typeTag int32) bool {
	switch typeTag {
	case ValMap, ValParcelable, ValList, ValSparseArray,
		ValParcelableArray, ValObjectArray, ValSerializable:
		return true
	default:
		return false
	}
}

// SkipWriteValue reads and discards one value written by Java's
// Parcel.writeValue(). The type tag has already been read by the caller and
// is passed in. Returns an error if the value cannot be skipped.
func (p *Parcel) SkipWriteValue(typeTag int32) error {
	if isLengthPrefixed(typeTag) {
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading length for type %d: %w", typeTag, err)
		}
		if length < 0 || int(length) > p.Len()-p.Position() {
			return fmt.Errorf("parcel: SkipWriteValue: type %d length %d exceeds the %d remaining bytes", typeTag, length, p.Len()-p.Position())
		}
		p.SetPosition(p.Position() + int(length))
		return nil
	}

	switch typeTag {
	case ValNull:
		// Nothing to read.
	case ValString:
		_, err := p.ReadString16()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading string: %w", err)
		}
	case ValInteger:
		_, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading int: %w", err)
		}
	case ValShort, ValByte, ValBoolean, ValChar:
		// All stored as int32 on the wire.
		_, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading small type %d: %w", typeTag, err)
		}
	case ValLong:
		_, err := p.ReadInt64()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading long: %w", err)
		}
	case ValFloat:
		_, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading float: %w", err)
		}
	case ValDouble:
		_, err := p.ReadInt64()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading double: %w", err)
		}
	case ValBundle:
		// Bundle: int32 length + data.
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading bundle length: %w", err)
		}
		if length > 0 {
			p.SetPosition(p.Position() + int(length))
		}
	case ValByteArray:
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading byte array length: %w", err)
		}
		if length > 0 {
			// Byte arrays are padded to 4-byte alignment.
			aligned := (int(length) + 3) &^ 3
			p.SetPosition(p.Position() + aligned)
		}
	case ValIntArray:
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading int array length: %w", err)
		}
		if length > 0 {
			p.SetPosition(p.Position() + int(length)*4)
		}
	case ValLongArray, ValDoubleArray:
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading long/double array length: %w", err)
		}
		if length > 0 {
			p.SetPosition(p.Position() + int(length)*8)
		}
	case ValStringArray:
		count, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading string array count: %w", err)
		}
		for i := int32(0); i < count; i++ {
			if _, err := p.ReadString16(); err != nil {
				return fmt.Errorf("parcel: SkipWriteValue: reading string array[%d]: %w", i, err)
			}
		}
	case ValBooleanArray:
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading bool array length: %w", err)
		}
		if length > 0 {
			p.SetPosition(p.Position() + int(length)*4)
		}
	case ValFloatArray:
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading float array length: %w", err)
		}
		if length > 0 {
			p.SetPosition(p.Position() + int(length)*4)
		}
	case ValShortArray, ValCharArray:
		length, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading short/char array length: %w", err)
		}
		if length > 0 {
			// Short and char arrays are written as int32 per element.
			p.SetPosition(p.Position() + int(length)*4)
		}
	case ValCharSequence:
		err := SkipCharSequence(p)
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteValue: reading charsequence: %w", err)
		}
	case ValSize:
		// Size: width + height (2 x int32).
		p.SetPosition(p.Position() + 8)
	case ValSizeF:
		// SizeF: width + height (2 x float = 2 x int32).
		p.SetPosition(p.Position() + 8)
	case ValIBinder:
		return fmt.Errorf("parcel: SkipWriteValue: cannot skip IBinder (type 15)")
	default:
		return fmt.Errorf("parcel: SkipWriteValue: unknown type tag %d", typeTag)
	}
	return nil
}

// ReadValueSpan reads one value written by Java's Parcel.writeValue(),
// including its type tag, and returns a copy of its raw bytes.
//
// Example: keep an unmodeled VAL_PARCELABLE payload to write back verbatim.
func (p *Parcel) ReadValueSpan() ([]byte, error) {
	start := p.Position()
	typeTag, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	if err := p.SkipWriteValue(typeTag); err != nil {
		return nil, err
	}
	end := p.Position()
	return append([]byte(nil), p.Data()[start:end]...), nil
}

// SkipWriteList reads and discards a list written by Java's
// Parcel.writeList(). Format: int32 count (or -1 for null), then for
// each element a writeValue() entry (int32 type tag + type-specific data).
func (p *Parcel) SkipWriteList() error {
	count, err := p.ReadInt32()
	if err != nil {
		return fmt.Errorf("parcel: SkipWriteList: reading count: %w", err)
	}
	if count < 0 {
		return nil // null list
	}
	if count > int32(maxListCount) {
		return fmt.Errorf("parcel: SkipWriteList: count %d exceeds limit %d", count, maxListCount)
	}
	for i := int32(0); i < count; i++ {
		typeTag, err := p.ReadInt32()
		if err != nil {
			return fmt.Errorf("parcel: SkipWriteList[%d]: reading type tag: %w", i, err)
		}
		if err := p.SkipWriteValue(typeTag); err != nil {
			return fmt.Errorf("parcel: SkipWriteList[%d]: %w", i, err)
		}
	}
	return nil
}

// WriteTypedList writes a list of Parcelable items.
// Writes int32 count (or -1 for nil slice), then marshals each item.
func WriteTypedList[T Parcelable](
	ctx context.Context,
	p *Parcel,
	items []T,
) error {
	if items == nil {
		p.WriteInt32(-1)
		return nil
	}

	if len(items) > math.MaxInt32 {
		return fmt.Errorf("parcel: WriteTypedList count %d exceeds int32 max", len(items))
	}

	p.WriteInt32(int32(len(items)))
	for i, item := range items {
		// Non-null indicator (1) before each element, matching AOSP's
		// writeTypedList which writes 1 for present elements.
		p.WriteInt32(1)
		if err := item.MarshalParcel(ctx, p); err != nil {
			return fmt.Errorf("parcel: marshaling list item %d: %w", i, err)
		}
	}

	return nil
}

// ReadTypedList reads a list of Parcelable items using the provided factory
// to create new instances. Returns nil if the count is -1.
func ReadTypedList[T Parcelable](
	p *Parcel,
	factory func() T,
) ([]T, error) {
	count, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}

	if count < 0 {
		return nil, nil
	}

	if int(count) > maxListCount {
		return nil, fmt.Errorf("parcel: ReadTypedList count %d exceeds limit %d", count, maxListCount)
	}

	items := make([]T, count)
	for i := range items {
		// Read per-element null indicator, matching AOSP's readTypedList.
		// 0 means null element (skip), non-zero means present.
		nullInd, err := p.ReadInt32()
		if err != nil {
			return nil, fmt.Errorf("parcel: reading list item %d null indicator: %w", i, err)
		}
		if nullInd == 0 {
			continue
		}

		items[i] = factory()
		if err := items[i].UnmarshalParcel(p); err != nil {
			return nil, fmt.Errorf("parcel: unmarshaling list item %d: %w", i, err)
		}
	}

	return items, nil
}
