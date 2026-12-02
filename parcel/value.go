package parcel

import (
	"context"
	"encoding/binary"
	"fmt"
)

// maxValueDepth bounds nested containers so hostile input cannot exhaust
// the stack.
const maxValueDepth = 64

// valueTag is a Java Parcel VAL_* type tag. It is unexported so that only
// this package can implement Value.
//
// Example: ValString's tag, written before a String16.
type valueTag int32

// Value is one value written by Java's Parcel.writeValue: a VAL_* type tag
// followed by that tag's body. The implementations are closed, one Go type
// per tag, so a decoded value always says exactly which Java type it was.
//
// Example: a Bundle entry value, a writeList element, a writeSparseArray value.
type Value interface {
	// Tag returns the VAL_* tag Parcel.writeValue writes for the value.
	//
	// Example: StringValue("x").Tag() is ValString.
	Tag() valueTag
}

// NullValue is VAL_NULL, a Java null.
//
// Example: a Bundle entry put with a null value.
type NullValue struct{}

// StringValue is VAL_STRING, a non-null java.lang.String (String16).
//
// Example: a Settings reply's "value" entry.
type StringValue string

// IntValue is VAL_INTEGER, a java.lang.Integer.
//
// Example: Bundle.putInt.
type IntValue int32

// ShortValue is VAL_SHORT, a java.lang.Short sent as one int32.
//
// Example: Bundle.putShort.
type ShortValue int16

// ByteValue is VAL_BYTE, a java.lang.Byte sent as one int32.
//
// Example: Bundle.putByte.
type ByteValue int8

// CharValue is VAL_CHAR, a java.lang.Character UTF-16 unit sent as one int32.
//
// Example: Bundle.putChar.
type CharValue uint16

// LongValue is VAL_LONG, a java.lang.Long.
//
// Example: Bundle.putLong.
type LongValue int64

// FloatValue is VAL_FLOAT, a java.lang.Float.
//
// Example: Bundle.putFloat.
type FloatValue float32

// DoubleValue is VAL_DOUBLE, a java.lang.Double.
//
// Example: Bundle.putDouble.
type DoubleValue float64

// BoolValue is VAL_BOOLEAN, a java.lang.Boolean sent as one int32 (1 = true).
//
// Example: Bundle.putBoolean.
type BoolValue bool

// SizeValue is VAL_SIZE, an android.util.Size.
//
// Example: Bundle.putSize.
type SizeValue struct{ Width, Height int32 }

// SizeFValue is VAL_SIZEF, an android.util.SizeF.
//
// Example: Bundle.putSizeF.
type SizeFValue struct{ Width, Height float32 }

// BinderValue is VAL_IBINDER, a strong binder reference.
//
// Example: Bundle.putBinder.
type BinderValue BinderReference

// ByteArrayValue is VAL_BYTEARRAY; nil is a null array.
//
// Example: Bundle.putByteArray.
type ByteArrayValue []byte

// BoolArrayValue is VAL_BOOLEANARRAY (one int32 per element); nil is null.
//
// Example: Bundle.putBooleanArray.
type BoolArrayValue []bool

// IntArrayValue is VAL_INTARRAY; nil is a null array.
//
// Example: Bundle.putIntArray.
type IntArrayValue []int32

// ShortArrayValue is VAL_SHORTARRAY (one int32 per element); nil is null.
//
// Example: Bundle.putShortArray.
type ShortArrayValue []int16

// CharArrayValue is VAL_CHARARRAY (one int32 per element); nil is null.
//
// Example: Bundle.putCharArray.
type CharArrayValue []uint16

// LongArrayValue is VAL_LONGARRAY; nil is a null array.
//
// Example: Bundle.putLongArray.
type LongArrayValue []int64

// FloatArrayValue is VAL_FLOATARRAY; nil is a null array.
//
// Example: Bundle.putFloatArray.
type FloatArrayValue []float32

// DoubleArrayValue is VAL_DOUBLEARRAY; nil is a null array.
//
// Example: Bundle.putDoubleArray.
type DoubleArrayValue []float64

// StringArrayValue is VAL_STRINGARRAY; nil is a null array and a nil
// element is a null string.
//
// Example: the "paths" extra of a MediaScanner broadcast.
type StringArrayValue []*string

// CharSequenceArrayValue is VAL_CHARSEQUENCEARRAY; nil is a null array.
//
// Example: Bundle.putCharSequenceArray.
type CharSequenceArrayValue []CharSequenceValue

// ListValue is VAL_LIST (Parcel.writeList); nil is a null list.
//
// Example: Bundle.putStringArrayList.
type ListValue []Value

// ObjectArrayValue is VAL_OBJECTARRAY (Parcel.writeArray); nil is null.
//
// Example: a pure Object[] written with writeValue.
type ObjectArrayValue []Value

// MapEntry is one key/value pair of a Parcel.writeMap map. Java writes the
// key with writeValue too, so a null key is a NullValue.
//
// Example: an AppOpsManager attribution tag and its entry.
type MapEntry struct {
	Key   Value
	Value Value
}

// MapValue is VAL_MAP (Parcel.writeMap) in wire order; nil is a null map.
//
// Example: a HashMap<String, Object> passed through writeValue.
type MapValue []MapEntry

// SparseArrayEntry is one key/value pair of a Parcel.writeSparseArray.
//
// Example: one per-user value of a SparseArray<Object>.
type SparseArrayEntry struct {
	Key   int32
	Value Value
}

// SparseArrayValue is VAL_SPARSEARRAY in wire order; nil is a null array.
//
// Example: Bundle.putSparseParcelableArray.
type SparseArrayValue []SparseArrayEntry

// SparseBoolEntry is one key/value pair of a Parcel.writeSparseBooleanArray.
//
// Example: one checked position of a list selection.
type SparseBoolEntry struct {
	Key   int32
	Value bool
}

// SparseBooleanArrayValue is VAL_SPARSEBOOLEANARRAY; nil is a null array.
//
// Example: a SparseBooleanArray passed through writeValue.
type SparseBooleanArrayValue []SparseBoolEntry

// BundleValue is VAL_BUNDLE; Bundle nil is a null Bundle.
//
// Example: Bundle.putBundle.
type BundleValue struct{ Bundle *BaseBundle }

// PersistableBundleValue is VAL_PERSISTABLEBUNDLE; Bundle nil is null.
//
// Example: Bundle.putParcelable with a PersistableBundle.
type PersistableBundleValue struct{ Bundle *BaseBundle }

// RawParcelable is VAL_PARCELABLE for a class this package does not decode:
// the creator class name and the bytes Parcelable.writeToParcel wrote,
// re-emitted verbatim. Reading rejects a body holding binder or
// file-descriptor objects, since plain bytes cannot carry them.
//
// Example: an Intent extra of an unmodelled Parcelable class.
type RawParcelable struct {
	Class string
	Body  []byte
}

// RawParcelableArray is VAL_PARCELABLEARRAY. Its elements carry no
// per-element length, so one unknown class would hide where the next
// element starts; the whole array body is kept verbatim instead.
//
// Example: Bundle.putParcelableArray.
type RawParcelableArray struct{ Body []byte }

// SerializableValue is VAL_SERIALIZABLE: the class name and the Java
// object serialization stream.
//
// Example: Bundle.putSerializable.
type SerializableValue struct {
	Class string
	Data  []byte
}

// Tag returns ValNull.
//
// Example: NullValue{}.Tag().
func (NullValue) Tag() valueTag { return valueTag(ValNull) }

// Tag returns ValString.
//
// Example: StringValue("a").Tag().
func (StringValue) Tag() valueTag { return valueTag(ValString) }

// Tag returns ValInteger.
//
// Example: IntValue(1).Tag().
func (IntValue) Tag() valueTag { return valueTag(ValInteger) }

// Tag returns ValShort.
//
// Example: ShortValue(1).Tag().
func (ShortValue) Tag() valueTag { return valueTag(ValShort) }

// Tag returns ValByte.
//
// Example: ByteValue(1).Tag().
func (ByteValue) Tag() valueTag { return valueTag(ValByte) }

// Tag returns ValChar.
//
// Example: CharValue('a').Tag().
func (CharValue) Tag() valueTag { return valueTag(ValChar) }

// Tag returns ValLong.
//
// Example: LongValue(1).Tag().
func (LongValue) Tag() valueTag { return valueTag(ValLong) }

// Tag returns ValFloat.
//
// Example: FloatValue(1).Tag().
func (FloatValue) Tag() valueTag { return valueTag(ValFloat) }

// Tag returns ValDouble.
//
// Example: DoubleValue(1).Tag().
func (DoubleValue) Tag() valueTag { return valueTag(ValDouble) }

// Tag returns ValBoolean.
//
// Example: BoolValue(true).Tag().
func (BoolValue) Tag() valueTag { return valueTag(ValBoolean) }

// Tag returns ValCharSequence.
//
// Example: CharSequenceValue{}.Tag().
func (CharSequenceValue) Tag() valueTag { return valueTag(ValCharSequence) }

// Tag returns ValSize.
//
// Example: SizeValue{}.Tag().
func (SizeValue) Tag() valueTag { return valueTag(ValSize) }

// Tag returns ValSizeF.
//
// Example: SizeFValue{}.Tag().
func (SizeFValue) Tag() valueTag { return valueTag(ValSizeF) }

// Tag returns ValIBinder.
//
// Example: BinderValue{}.Tag().
func (BinderValue) Tag() valueTag { return valueTag(ValIBinder) }

// Tag returns ValByteArray.
//
// Example: ByteArrayValue(nil).Tag().
func (ByteArrayValue) Tag() valueTag { return valueTag(ValByteArray) }

// Tag returns ValBooleanArray.
//
// Example: BoolArrayValue(nil).Tag().
func (BoolArrayValue) Tag() valueTag { return valueTag(ValBooleanArray) }

// Tag returns ValIntArray.
//
// Example: IntArrayValue(nil).Tag().
func (IntArrayValue) Tag() valueTag { return valueTag(ValIntArray) }

// Tag returns ValShortArray.
//
// Example: ShortArrayValue(nil).Tag().
func (ShortArrayValue) Tag() valueTag { return valueTag(ValShortArray) }

// Tag returns ValCharArray.
//
// Example: CharArrayValue(nil).Tag().
func (CharArrayValue) Tag() valueTag { return valueTag(ValCharArray) }

// Tag returns ValLongArray.
//
// Example: LongArrayValue(nil).Tag().
func (LongArrayValue) Tag() valueTag { return valueTag(ValLongArray) }

// Tag returns ValFloatArray.
//
// Example: FloatArrayValue(nil).Tag().
func (FloatArrayValue) Tag() valueTag { return valueTag(ValFloatArray) }

// Tag returns ValDoubleArray.
//
// Example: DoubleArrayValue(nil).Tag().
func (DoubleArrayValue) Tag() valueTag { return valueTag(ValDoubleArray) }

// Tag returns ValStringArray.
//
// Example: StringArrayValue(nil).Tag().
func (StringArrayValue) Tag() valueTag { return valueTag(ValStringArray) }

// Tag returns ValCharSequenceArr.
//
// Example: CharSequenceArrayValue(nil).Tag().
func (CharSequenceArrayValue) Tag() valueTag { return valueTag(ValCharSequenceArr) }

// Tag returns ValList.
//
// Example: ListValue(nil).Tag().
func (ListValue) Tag() valueTag { return valueTag(ValList) }

// Tag returns ValObjectArray.
//
// Example: ObjectArrayValue(nil).Tag().
func (ObjectArrayValue) Tag() valueTag { return valueTag(ValObjectArray) }

// Tag returns ValMap.
//
// Example: MapValue(nil).Tag().
func (MapValue) Tag() valueTag { return valueTag(ValMap) }

// Tag returns ValSparseArray.
//
// Example: SparseArrayValue(nil).Tag().
func (SparseArrayValue) Tag() valueTag { return valueTag(ValSparseArray) }

// Tag returns ValSparseBooleanArray.
//
// Example: SparseBooleanArrayValue(nil).Tag().
func (SparseBooleanArrayValue) Tag() valueTag { return valueTag(ValSparseBooleanArray) }

// Tag returns ValBundle.
//
// Example: BundleValue{}.Tag().
func (BundleValue) Tag() valueTag { return valueTag(ValBundle) }

// Tag returns ValPersistableBundle.
//
// Example: PersistableBundleValue{}.Tag().
func (PersistableBundleValue) Tag() valueTag { return valueTag(ValPersistableBundle) }

// Tag returns ValParcelable.
//
// Example: RawParcelable{}.Tag().
func (RawParcelable) Tag() valueTag { return valueTag(ValParcelable) }

// Tag returns ValParcelableArray.
//
// Example: RawParcelableArray{}.Tag().
func (RawParcelableArray) Tag() valueTag { return valueTag(ValParcelableArray) }

// Tag returns ValSerializable.
//
// Example: SerializableValue{}.Tag().
func (SerializableValue) Tag() valueTag { return valueTag(ValSerializable) }

// ReadValue reads one Parcel.writeValue value, tag included.
//
// Example: decode a writeList element.
func (p *Parcel) ReadValue() (_ Value, err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	value, err := p.readValue(0)
	if err != nil {
		return nil, err
	}
	scope.Commit()
	return value, nil
}

// SkipWriteValue reads and discards the body of one Parcel.writeValue value
// whose tag the caller has already read.
//
// Example: step over an unmodelled field written with writeValue.
func (p *Parcel) SkipWriteValue(typeTag int32) (err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	if _, err := p.readValueBody(typeTag, 0); err != nil {
		return err
	}
	return p.rollbackFDActionsSince(scope.mark.index)
}

// ReadValueSpan reads one Parcel.writeValue value, tag included, and
// returns a copy of its raw bytes, not transferable descriptors or object offsets.
//
// Example: keep an object-free value to write back verbatim.
func (p *Parcel) ReadValueSpan() (_ []byte, err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	start := p.Position()
	if _, err := p.readValue(0); err != nil {
		return nil, err
	}
	if err := p.rollbackFDActionsSince(scope.mark.index); err != nil {
		return nil, err
	}
	return append([]byte(nil), p.Data()[start:p.Position()]...), nil
}

// SkipWriteList reads and discards a Parcel.writeList list.
//
// Example: step over an unmodelled List field.
func (p *Parcel) SkipWriteList() (err error) {
	scope := p.BeginFDDecode()
	defer scope.Finish(&err)
	if _, err := p.readValueList(0); err != nil {
		return err
	}
	return p.rollbackFDActionsSince(scope.mark.index)
}

// WriteValue writes v as Parcel.writeValue does: the tag, a length prefix
// for length-prefixed tags, and the body.
//
// Example: write a Bundle entry value after its key.
func (p *Parcel) WriteValue(
	ctx context.Context,
	v Value,
) error {
	tag := int32(v.Tag())
	p.WriteInt32(tag)
	if !isLengthPrefixed(tag) {
		return p.writeValueBody(ctx, v)
	}
	lengthPos := p.Len()
	p.WriteInt32(-1)
	start := p.Len()
	if err := p.writeValueBody(ctx, v); err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(p.Data()[lengthPos:], uint32(p.Len()-start))
	return nil
}

// readValue reads a tag and its body, depth containers deep.
//
// Example: a list element inside a Bundle.
func (p *Parcel) readValue(depth int) (Value, error) {
	tag, err := p.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("parcel: reading value tag: %w", err)
	}
	return p.readValueBody(tag, depth)
}

// readValueBody reads the body of tag and, for a length-prefixed tag,
// checks the prefix against the bytes the body used.
//
// Example: a VAL_MAP body after its tag.
func (p *Parcel) readValueBody(
	tag int32,
	depth int,
) (Value, error) {
	if depth > maxValueDepth {
		return nil, fmt.Errorf("parcel: values nested deeper than %d", maxValueDepth)
	}
	if !isLengthPrefixed(tag) {
		return p.readValueContent(tag, depth, -1)
	}
	length, err := p.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("parcel: reading length of value type %d: %w", tag, err)
	}
	if length < 0 || int(length) > p.Len()-p.Position() {
		return nil, fmt.Errorf("parcel: value type %d length %d exceeds the %d remaining bytes", tag, length, p.Len()-p.Position())
	}
	start := p.Position()
	end := start + int(length)
	previous := p.ReadLimit()
	p.SetReadLimit(end)
	defer p.SetReadLimit(previous)
	v, err := p.readValueContent(tag, depth, end)
	if err != nil {
		return nil, err
	}
	if p.Position() != end {
		return nil, fmt.Errorf("parcel: value type %d used %d bytes, length prefix says %d", tag, p.Position()-start, length)
	}
	return v, nil
}

// readValueContent decodes the body of tag. end is the body's end for a
// length-prefixed tag and -1 otherwise.
//
// Example: a VAL_STRING body.
func (p *Parcel) readValueContent(
	tag int32,
	depth int,
	end int,
) (Value, error) {
	switch tag {
	case ValNull:
		return NullValue{}, nil
	case ValString:
		s, err := p.ReadString16()
		return StringValue(s), err
	case ValInteger:
		w, err := p.ReadInt32()
		return IntValue(w), err
	case ValShort:
		w, err := p.ReadInt32()
		return ShortValue(w), err
	case ValByte:
		w, err := p.ReadInt32()
		return ByteValue(w), err
	case ValChar:
		w, err := p.ReadInt32()
		return CharValue(w), err
	case ValBoolean:
		w, err := p.ReadInt32()
		return BoolValue(w == 1), err
	case ValLong:
		v, err := p.ReadInt64()
		return LongValue(v), err
	case ValFloat:
		v, err := p.ReadFloat32()
		return FloatValue(v), err
	case ValDouble:
		v, err := p.ReadFloat64()
		return DoubleValue(v), err
	case ValCharSequence:
		return p.readCharSequence()
	case ValSize:
		return p.readSize()
	case ValSizeF:
		return p.readSizeF()
	case ValIBinder:
		r, err := p.ReadBinderReference()
		return BinderValue(r), err
	case ValByteArray:
		v, err := p.ReadByteArray()
		return ByteArrayValue(v), err
	case ValBooleanArray, ValIntArray, ValShortArray, ValCharArray:
		return p.readWordArray(tag)
	case ValLongArray, ValDoubleArray:
		return p.readDoubleWordArray(tag)
	case ValFloatArray:
		return p.readFloatArray()
	case ValStringArray:
		return p.readStringArray()
	case ValCharSequenceArr:
		return p.readCharSequenceArray()
	case ValList:
		v, err := p.readValueList(depth)
		return ListValue(v), err
	case ValObjectArray:
		v, err := p.readValueList(depth)
		return ObjectArrayValue(v), err
	case ValMap:
		return p.readMap(depth)
	case ValSparseArray:
		return p.readSparseArray(depth)
	case ValSparseBooleanArray:
		return p.readSparseBooleanArray()
	case ValBundle:
		b, err := p.readBaseBundle(depth)
		return BundleValue{Bundle: b}, err
	case ValPersistableBundle:
		b, err := p.readBaseBundle(depth)
		return PersistableBundleValue{Bundle: b}, err
	case ValParcelable:
		return p.readParcelable(end)
	case ValParcelableArray:
		body, err := p.readRawBody(end)
		return RawParcelableArray{Body: body}, err
	case ValSerializable:
		return p.readSerializable()
	default:
		return nil, fmt.Errorf("parcel: unknown value type %d", tag)
	}
}

// readArrayCount reads an array's int32 count. -1 is a null array; any
// other negative count, or one that cannot fit in the remaining bytes at
// minElemBytes per element, is an error.
//
// Example: the count before a writeList list.
func (p *Parcel) readArrayCount(minElemBytes int) (int, error) {
	count, err := p.ReadInt32()
	if err != nil {
		return 0, fmt.Errorf("parcel: reading array count: %w", err)
	}
	switch {
	case count == -1:
		return -1, nil
	case count < 0:
		return 0, fmt.Errorf("parcel: negative array count %d", count)
	case int(count) > (p.Len()-p.Position())/minElemBytes:
		return 0, fmt.Errorf("parcel: array count %d exceeds the %d remaining bytes", count, p.Len()-p.Position())
	}
	return int(count), nil
}

// readSize reads an android.util.Size body.
//
// Example: a VAL_SIZE value.
func (p *Parcel) readSize() (Value, error) {
	w, err := p.ReadInt32()
	if err != nil {
		return nil, err
	}
	h, err := p.ReadInt32()
	return SizeValue{Width: w, Height: h}, err
}

// readSizeF reads an android.util.SizeF body.
//
// Example: a VAL_SIZEF value.
func (p *Parcel) readSizeF() (Value, error) {
	w, err := p.ReadFloat32()
	if err != nil {
		return nil, err
	}
	h, err := p.ReadFloat32()
	return SizeFValue{Width: w, Height: h}, err
}

// readArrayWords reads the shared nullable one-word array body.
//
// Example: VAL_INTARRAY stores its elements as signed int32 values.
func (p *Parcel) readArrayWords() ([]int32, error) {
	count, err := p.readArrayCount(4)
	if err != nil || count < 0 {
		return nil, err
	}
	words := make([]int32, count)
	for i := range words {
		if words[i], err = p.ReadInt32(); err != nil {
			return nil, err
		}
	}
	return words, nil
}

// readWordArray reads an array whose elements are one int32 each: boolean,
// int, short or char arrays, as tag says.
//
// Example: a VAL_INTARRAY value.
func (p *Parcel) readWordArray(tag int32) (Value, error) {
	words, err := p.readArrayWords()
	if err != nil || words == nil {
		return nullWordArray(tag), err
	}
	count := len(words)
	switch tag {
	case ValBooleanArray:
		out := make(BoolArrayValue, count)
		for i, w := range words {
			out[i] = w != 0
		}
		return out, nil
	case ValShortArray:
		out := make(ShortArrayValue, count)
		for i, w := range words {
			out[i] = int16(w)
		}
		return out, nil
	case ValCharArray:
		out := make(CharArrayValue, count)
		for i, w := range words {
			out[i] = uint16(w)
		}
		return out, nil
	default:
		return IntArrayValue(words), nil
	}
}

// nullWordArray returns the null array value of a one-word-per-element tag.
//
// Example: a VAL_BOOLEANARRAY with count -1.
func nullWordArray(tag int32) Value {
	switch tag {
	case ValBooleanArray:
		return BoolArrayValue(nil)
	case ValShortArray:
		return ShortArrayValue(nil)
	case ValCharArray:
		return CharArrayValue(nil)
	default:
		return IntArrayValue(nil)
	}
}

// readDoubleWordArray reads a long or double array, as tag says.
//
// Example: a VAL_LONGARRAY value.
func (p *Parcel) readDoubleWordArray(tag int32) (Value, error) {
	count, err := p.readArrayCount(8)
	if err != nil {
		return nil, err
	}
	switch tag {
	case ValDoubleArray:
		if count < 0 {
			return DoubleArrayValue(nil), nil
		}
		out := make(DoubleArrayValue, count)
		for i := range out {
			if out[i], err = p.ReadFloat64(); err != nil {
				return nil, err
			}
		}
		return out, nil
	default:
		if count < 0 {
			return LongArrayValue(nil), nil
		}
		out := make(LongArrayValue, count)
		for i := range out {
			if out[i], err = p.ReadInt64(); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
}

// readFloatArray reads a float array.
//
// Example: a VAL_FLOATARRAY value.
func (p *Parcel) readFloatArray() (Value, error) {
	count, err := p.readArrayCount(4)
	if err != nil || count < 0 {
		return FloatArrayValue(nil), err
	}
	out := make(FloatArrayValue, count)
	for i := range out {
		if out[i], err = p.ReadFloat32(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// readStringArray reads a String16 array with nullable elements.
//
// Example: a VAL_STRINGARRAY value.
func (p *Parcel) readStringArray() (Value, error) {
	count, err := p.readArrayCount(4)
	if err != nil || count < 0 {
		return StringArrayValue(nil), err
	}
	out := make(StringArrayValue, count)
	for i := range out {
		if out[i], err = p.ReadNullableString16(); err != nil {
			return nil, fmt.Errorf("parcel: string array element %d: %w", i, err)
		}
	}
	return out, nil
}

// readCharSequenceArray reads a CharSequence array.
//
// Example: a VAL_CHARSEQUENCEARRAY value.
func (p *Parcel) readCharSequenceArray() (Value, error) {
	count, err := p.readArrayCount(4)
	if err != nil || count < 0 {
		return CharSequenceArrayValue(nil), err
	}
	out := make(CharSequenceArrayValue, count)
	for i := range out {
		if out[i], err = p.readCharSequence(); err != nil {
			return nil, fmt.Errorf("parcel: CharSequence array element %d: %w", i, err)
		}
	}
	return out, nil
}

// readValueList reads a writeList or writeArray body: a count and that many
// writeValue values.
//
// Example: a VAL_LIST value.
func (p *Parcel) readValueList(depth int) ([]Value, error) {
	count, err := p.readArrayCount(4)
	if err != nil || count < 0 {
		return nil, err
	}
	out := make([]Value, count)
	for i := range out {
		if out[i], err = p.readValue(depth + 1); err != nil {
			return nil, fmt.Errorf("parcel: list element %d: %w", i, err)
		}
	}
	return out, nil
}

// readMap reads a writeMap body in wire order.
//
// Example: a VAL_MAP value.
func (p *Parcel) readMap(depth int) (Value, error) {
	count, err := p.readArrayCount(8)
	if err != nil || count < 0 {
		return MapValue(nil), err
	}
	out := make(MapValue, count)
	for i := range out {
		if out[i].Key, err = p.readValue(depth + 1); err != nil {
			return nil, fmt.Errorf("parcel: map entry %d key: %w", i, err)
		}
		if out[i].Value, err = p.readValue(depth + 1); err != nil {
			return nil, fmt.Errorf("parcel: map entry %d value: %w", i, err)
		}
	}
	return out, nil
}

// readSparseArray reads a writeSparseArray body in wire order.
//
// Example: a VAL_SPARSEARRAY value.
func (p *Parcel) readSparseArray(depth int) (Value, error) {
	count, err := p.readArrayCount(8)
	if err != nil || count < 0 {
		return SparseArrayValue(nil), err
	}
	out := make(SparseArrayValue, count)
	for i := range out {
		if out[i].Key, err = p.ReadInt32(); err != nil {
			return nil, fmt.Errorf("parcel: sparse array entry %d key: %w", i, err)
		}
		if out[i].Value, err = p.readValue(depth + 1); err != nil {
			return nil, fmt.Errorf("parcel: sparse array key %d: %w", out[i].Key, err)
		}
	}
	return out, nil
}

// readSparseBooleanArray reads a writeSparseBooleanArray body.
//
// Example: a VAL_SPARSEBOOLEANARRAY value.
func (p *Parcel) readSparseBooleanArray() (Value, error) {
	count, err := p.readArrayCount(8)
	if err != nil || count < 0 {
		return SparseBooleanArrayValue(nil), err
	}
	out := make(SparseBooleanArrayValue, count)
	for i := range out {
		if out[i].Key, err = p.ReadInt32(); err != nil {
			return nil, err
		}
		w, err := p.ReadInt32()
		if err != nil {
			return nil, err
		}
		out[i].Value = w != 0
	}
	return out, nil
}

// readRawBody copies the bytes up to end, rejecting binder or
// file-descriptor objects inside them.
//
// Example: the body of an unregistered VAL_PARCELABLE.
func (p *Parcel) readRawBody(end int) ([]byte, error) {
	start := p.Position()
	for _, off := range p.Objects() {
		if off >= uint64(start) && off < uint64(end) {
			return nil, fmt.Errorf("parcel: raw value at %d holds a binder object at %d that bytes cannot carry", start, off)
		}
	}
	body := append([]byte(nil), p.Data()[start:end]...)
	p.SetPosition(end)
	return body, nil
}

// expectEnd checks that a length-prefixed body ends at end.
//
// Example: a null Parcelable whose prefix covers only the class name.
func (p *Parcel) expectEnd(end int) error {
	if p.Position() != end {
		return fmt.Errorf("parcel: %d unexpected bytes in a value body", end-p.Position())
	}
	return nil
}

// readSerializable reads a VAL_SERIALIZABLE body: class name and stream.
//
// Example: Bundle.putSerializable.
func (p *Parcel) readSerializable() (Value, error) {
	class, err := p.ReadNullableString16()
	if err != nil {
		return nil, fmt.Errorf("parcel: reading serializable class: %w", err)
	}
	if class == nil {
		return NullValue{}, nil
	}
	data, err := p.ReadByteArray()
	if err != nil {
		return nil, fmt.Errorf("parcel: reading serializable data: %w", err)
	}
	return SerializableValue{Class: *class, Data: data}, nil
}

// writeValueBody writes the body of v without its tag.
//
// Example: the String16 of a StringValue.
func (p *Parcel) writeValueBody(
	ctx context.Context,
	v Value,
) error {
	switch v := v.(type) {
	case NullValue:
	case StringValue:
		p.WriteString16(string(v))
	case IntValue:
		p.WriteInt32(int32(v))
	case ShortValue:
		p.WriteInt32(int32(v))
	case ByteValue:
		p.WriteInt32(int32(v))
	case CharValue:
		p.WriteInt32(int32(v))
	case BoolValue:
		p.WriteInt32(boolWord(bool(v)))
	case LongValue:
		p.WriteInt64(int64(v))
	case FloatValue:
		p.WriteFloat32(float32(v))
	case DoubleValue:
		p.WriteFloat64(float64(v))
	case CharSequenceValue:
		p.writeCharSequence(v)
	case SizeValue:
		p.WriteInt32(v.Width)
		p.WriteInt32(v.Height)
	case SizeFValue:
		p.WriteFloat32(v.Width)
		p.WriteFloat32(v.Height)
	case BinderValue:
		return p.WriteBinderReference(ctx, BinderReference(v))
	case ByteArrayValue:
		p.WriteByteArray(v)
	case BoolArrayValue, IntArrayValue, ShortArrayValue, CharArrayValue,
		LongArrayValue, FloatArrayValue, DoubleArrayValue,
		StringArrayValue, CharSequenceArrayValue, SparseBooleanArrayValue:
		p.writeScalarArray(v)
	case ListValue:
		return p.writeValueList(ctx, v)
	case ObjectArrayValue:
		return p.writeValueList(ctx, v)
	case MapValue:
		return p.writeMap(ctx, v)
	case SparseArrayValue:
		return p.writeSparseArray(ctx, v)
	case BundleValue:
		return p.WriteBaseBundle(ctx, v.Bundle)
	case PersistableBundleValue:
		return p.WriteBaseBundle(ctx, v.Bundle)
	case ParcelableValue:
		return p.writeParcelable(ctx, v)
	case RawParcelable:
		p.WriteString16(v.Class)
		p.WriteRawBytes(v.Body)
	case RawParcelableArray:
		p.WriteRawBytes(v.Body)
	case SerializableValue:
		p.WriteString16(v.Class)
		p.WriteByteArray(v.Data)
	default:
		return fmt.Errorf("parcel: unsupported value %T", v)
	}
	return nil
}

// writeScalarArray writes a counted array of non-container elements; a
// nil slice is a null array (-1).
//
// Example: an IntArrayValue body.
func (p *Parcel) writeScalarArray(v Value) {
	switch v := v.(type) {
	case BoolArrayValue:
		p.writeCount(v == nil, len(v))
		for _, b := range v {
			p.WriteInt32(boolWord(b))
		}
	case IntArrayValue:
		p.writeCount(v == nil, len(v))
		for _, w := range v {
			p.WriteInt32(w)
		}
	case ShortArrayValue:
		p.writeCount(v == nil, len(v))
		for _, w := range v {
			p.WriteInt32(int32(w))
		}
	case CharArrayValue:
		p.writeCount(v == nil, len(v))
		for _, w := range v {
			p.WriteInt32(int32(w))
		}
	case LongArrayValue:
		p.writeCount(v == nil, len(v))
		for _, w := range v {
			p.WriteInt64(w)
		}
	case FloatArrayValue:
		p.writeCount(v == nil, len(v))
		for _, f := range v {
			p.WriteFloat32(f)
		}
	case DoubleArrayValue:
		p.writeCount(v == nil, len(v))
		for _, f := range v {
			p.WriteFloat64(f)
		}
	case StringArrayValue:
		p.writeCount(v == nil, len(v))
		for _, s := range v {
			p.WriteNullableString16(s)
		}
	case CharSequenceArrayValue:
		p.writeCount(v == nil, len(v))
		for _, cs := range v {
			p.writeCharSequence(cs)
		}
	case SparseBooleanArrayValue:
		p.writeCount(v == nil, len(v))
		for _, e := range v {
			p.WriteInt32(e.Key)
			p.WriteInt32(boolWord(e.Value))
		}
	}
}

// writeCount writes an array count, or -1 for a null array.
//
// Example: the count before a list's elements.
func (p *Parcel) writeCount(
	null bool,
	count int,
) {
	switch {
	case null:
		p.WriteInt32(-1)
	default:
		p.WriteInt32(int32(count))
	}
}

// writeValueList writes a writeList or writeArray body.
//
// Example: a ListValue body.
func (p *Parcel) writeValueList(
	ctx context.Context,
	values []Value,
) error {
	p.writeCount(values == nil, len(values))
	for i, e := range values {
		if err := p.WriteValue(ctx, e); err != nil {
			return fmt.Errorf("parcel: list element %d: %w", i, err)
		}
	}
	return nil
}

// writeMap writes a writeMap body in entry order.
//
// Example: a MapValue body.
func (p *Parcel) writeMap(
	ctx context.Context,
	m MapValue,
) error {
	p.writeCount(m == nil, len(m))
	for i, e := range m {
		if err := p.WriteValue(ctx, e.Key); err != nil {
			return fmt.Errorf("parcel: map entry %d key: %w", i, err)
		}
		if err := p.WriteValue(ctx, e.Value); err != nil {
			return fmt.Errorf("parcel: map entry %d value: %w", i, err)
		}
	}
	return nil
}

// writeSparseArray writes a writeSparseArray body in entry order.
//
// Example: a SparseArrayValue body.
func (p *Parcel) writeSparseArray(
	ctx context.Context,
	a SparseArrayValue,
) error {
	p.writeCount(a == nil, len(a))
	for _, e := range a {
		p.WriteInt32(e.Key)
		if err := p.WriteValue(ctx, e.Value); err != nil {
			return fmt.Errorf("parcel: sparse array key %d: %w", e.Key, err)
		}
	}
	return nil
}

// boolWord is Java's int encoding of a boolean.
//
// Example: boolWord(true) is 1.
func boolWord(b bool) int32 {
	if b {
		return 1
	}
	return 0
}
