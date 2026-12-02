package parcel

import "fmt"

// CharSequenceValue is an Android CharSequence as TextUtils.writeToParcel
// writes it. Text nil is a null CharSequence. Spans nil marks a plain
// (unstyled) sequence; for a styled one it holds the raw span records up
// to and including the 0 terminator, kept verbatim because each span
// type has its own payload layout.
//
// Example: a VAL_CHARSEQUENCE Bundle value such as a notification title.
type CharSequenceValue struct {
	Text  *string
	Spans []byte
}

// WriteCharSequence writes a lossless nullable Android CharSequence body.
//
// Example: preserve validated spans in a package label.
func (p *Parcel) WriteCharSequence(value CharSequenceValue) {
	p.writeCharSequence(value)
}

// ReadCharSequence reads a nullable Android CharSequence including its spans.
//
// Example: re-emit a styled package label without projecting it to plain text.
func (p *Parcel) ReadCharSequence() (CharSequenceValue, error) {
	return p.readCharSequence()
}

// WritePlainCharSequence writes a nullable, unstyled Android CharSequence.
//
// Example: serialize a Bluetooth route name for the destination API.
func WritePlainCharSequence(p *Parcel, text *string) {
	p.writeCharSequence(CharSequenceValue{Text: text})
}

// ReadPlainCharSequence reads the text and validates and skips its spans.
//
// Example: decode a route name and leave the next field aligned.
func ReadPlainCharSequence(p *Parcel) (*string, error) {
	cs, err := p.readCharSequence()
	return cs.Text, err
}

// SkipCharSequence consumes the same wire format as ReadPlainCharSequence.
//
// Example: skip an unknown list value without losing the following field.
func SkipCharSequence(p *Parcel) error {
	_, err := p.readCharSequence()
	return err
}

// writeCharSequence writes cs in the TextUtils layout: kind (1 plain,
// 0 styled), the text for the target API, then the styled span records.
//
// Example: re-emit a decoded styled title byte-for-byte.
func (p *Parcel) writeCharSequence(cs CharSequenceValue) {
	switch {
	case cs.Spans == nil:
		p.WriteInt32(1)
	default:
		p.WriteInt32(0)
	}
	switch p.TargetAPILevel() {
	case 29:
		p.WriteNullableString16(cs.Text)
	default:
		p.WriteNullableString(cs.Text)
	}
	if cs.Text != nil {
		p.WriteRawBytes(cs.Spans)
	}
}

// readCharSequence reads the TextUtils layout, validating each span record
// and keeping a styled sequence's records as raw bytes.
//
// Example: decode a VAL_CHARSEQUENCE value.
func (p *Parcel) readCharSequence() (CharSequenceValue, error) {
	kind, err := p.ReadInt32()
	if err != nil {
		return CharSequenceValue{}, err
	}
	if kind != 0 && kind != 1 {
		return CharSequenceValue{}, fmt.Errorf("parcel: invalid CharSequence kind %d", kind)
	}
	var text *string
	switch p.TargetAPILevel() {
	case 29:
		text, err = p.ReadNullableString16()
	default:
		text, err = p.ReadNullableString()
	}
	if err != nil || text == nil || kind == 1 {
		return CharSequenceValue{Text: text}, err
	}
	start := p.Position()
	for {
		spanType, err := p.ReadInt32()
		if err != nil {
			return CharSequenceValue{}, fmt.Errorf("parcel: reading span type: %w", err)
		}
		if spanType == 0 {
			return CharSequenceValue{Text: text, Spans: append([]byte(nil), p.Data()[start:p.Position()]...)}, nil
		}
		if err := skipParcelableSpan(p, spanType); err != nil {
			return CharSequenceValue{}, fmt.Errorf("parcel: span type %d: %w", spanType, err)
		}
	}
}

// skipSpanWords consumes checked 32-bit span fields.
//
// Example: consume the start, end and flags of a span.
func skipSpanWords(p *Parcel, count int) error {
	_, err := p.Read(count * 4)
	return err
}

// skipSpanString consumes a nullable String16 span field.
//
// Example: consume a typeface family name.
func skipSpanString(p *Parcel) error {
	_, err := p.ReadNullableString16()
	return err
}

// skipSpanLocale consumes the profile-specific LocaleList body.
//
// Example: consume a locale span's language tags.
func skipSpanLocale(p *Parcel) error {
	if p.TargetAPILevel() == 29 {
		_, err := p.ReadNullableString16()
		return err
	}
	_, err := p.ReadNullableString()
	return err
}

// skipSpanIntArray consumes a checked Android int array, including null.
//
// Example: consume one ColorStateList state specification.
func skipSpanIntArray(p *Parcel) error {
	count, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if count == -1 {
		return nil
	}
	if count < 0 || count > maxListCount || int64(count)*4 > int64(p.Len()-p.Position()) {
		return fmt.Errorf("parcel: invalid span array length %d", count)
	}
	return skipSpanWords(p, int(count))
}

// skipSpanColorStateList consumes the variable arrays in a ColorStateList.
//
// Example: consume a text appearance's state-dependent color.
func skipSpanColorStateList(p *Parcel) error {
	count, err := p.ReadInt32()
	if err != nil {
		return err
	}
	if count < 0 || count > maxListCount || int64(count)*4 > int64(p.Len()-p.Position()) {
		return fmt.Errorf("parcel: invalid color state count %d", count)
	}
	for range count {
		if err := skipSpanIntArray(p); err != nil {
			return err
		}
	}
	return skipSpanIntArray(p)
}

// skipTextAppearanceSpan consumes the full Android TextAppearance payload.
//
// Example: skip nested color lists and a nullable LocaleList.
func skipTextAppearanceSpan(p *Parcel) error {
	if err := skipSpanString(p); err != nil {
		return err
	}
	if err := skipSpanWords(p, 2); err != nil {
		return err
	}
	for range 2 {
		present, err := p.ReadInt32()
		if err != nil {
			return err
		}
		if present != 0 {
			if err := skipSpanColorStateList(p); err != nil {
				return err
			}
		}
	}
	if err := skipSpanWords(p, 3); err != nil {
		return err
	}
	class, err := p.ReadNullableString16()
	if err != nil {
		return err
	}
	if class != nil {
		if *class != "android.os.LocaleList" {
			return fmt.Errorf("parcel: unexpected text appearance locale class %q", *class)
		}
		if err := skipSpanLocale(p); err != nil {
			return err
		}
	}
	if err := skipSpanWords(p, 8); err != nil {
		return err
	}
	if err := skipSpanString(p); err != nil {
		return err
	}
	return skipSpanString(p)
}

// skipParcelableSpan validates a source-supported span payload and location.
//
// Example: skip an Android TextUtils foreground color span.
func skipParcelableSpan(p *Parcel, spanType int32) error {
	var err error
	switch spanType {
	case 1, 11:
		err = skipSpanString(p)
	case 2, 3, 4, 12, 21, 28:
		err = skipSpanWords(p, 1)
	case 5, 6, 14, 15:
	case 7:
		count := 2
		if p.TargetAPILevel() == 29 {
			count = 1
		}
		err = skipSpanWords(p, count)
	case 8:
		err = skipSpanWords(p, 4)
	case 9:
		err = skipSpanWords(p, 3)
	case 10, 16:
		err = skipSpanWords(p, 2)
	case 13:
		if err = skipSpanString(p); err == nil {
			err = skipSpanWords(p, 2)
		}
	case 17:
		err = skipTextAppearanceSpan(p)
	case 18:
		if err = skipSpanString(p); err == nil {
			err = skipSpanString(p)
		}
	case 23:
		err = skipSpanLocale(p)
	default:
		return fmt.Errorf("unsupported span type %d", spanType)
	}
	if err != nil {
		return err
	}
	return skipSpanWords(p, 3)
}
