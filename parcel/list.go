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
	ValNull               int32 = -1
	ValString             int32 = 0
	ValInteger            int32 = 1
	ValMap                int32 = 2
	ValBundle             int32 = 3
	ValParcelable         int32 = 4
	ValShort              int32 = 5
	ValLong               int32 = 6
	ValFloat              int32 = 7
	ValDouble             int32 = 8
	ValBoolean            int32 = 9
	ValCharSequence       int32 = 10
	ValList               int32 = 11
	ValSparseArray        int32 = 12
	ValByteArray          int32 = 13
	ValStringArray        int32 = 14
	ValIBinder            int32 = 15
	ValParcelableArray    int32 = 16
	ValObjectArray        int32 = 17
	ValIntArray           int32 = 18
	ValLongArray          int32 = 19
	ValByte               int32 = 20
	ValSerializable       int32 = 21
	ValSparseBooleanArray int32 = 22
	ValBooleanArray       int32 = 23
	ValCharSequenceArr    int32 = 24
	ValPersistableBundle  int32 = 25
	ValSize               int32 = 26
	ValSizeF              int32 = 27
	ValDoubleArray        int32 = 28
	ValChar               int32 = 29
	ValShortArray         int32 = 30
	ValCharArray          int32 = 31
	ValFloatArray         int32 = 32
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
) (_ []T, err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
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

	scope.Commit()
	return items, nil
}
