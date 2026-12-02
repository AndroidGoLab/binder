//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"

	"github.com/buger/jsonparser"
)

const (
	// nativeJSONFieldMaskBits is the maximum schema width tracked by a uint64.
	//
	// Example: an object with 65 fields is rejected rather than leaving its last field unchecked.
	nativeJSONFieldMaskBits = 64
)

// decodeNativeStdioJSONFromReader checks one bounded stdio message before decoding its typed fields.
//
// Example: equivalent repeat keys, unknown fields, and trailing replies are protocol failures.
func decodeNativeStdioJSONFromReader[T any](
	reader io.Reader,
	limit int,
) (T, error) {
	var value T
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if err != nil {
		return value, err
	}
	if len(data) > limit {
		return value, fmt.Errorf("native stdio message exceeds %d bytes", limit)
	}
	return decodeNativeStdioJSON[T](data)
}

// decodeNativeStdioJSON checks an already bounded buffer without first copying its bytes.
//
// Example: validate a large read response directly in the child output buffer.
func decodeNativeStdioJSON[T any](data []byte) (T, error) {
	var value T
	// Validate the full grammar and EOF first. The structural pass below visits
	// field names without materializing another copy of large string values.
	if !json.Valid(data) {
		return value, fmt.Errorf("expected precisely one valid native stdio JSON message")
	}
	data = bytes.TrimSpace(data)
	var err error
	scan := nativeJSONFields{shape: reflect.TypeFor[T]()}
	switch data[0] {
	case '{':
		err = scan.check(data, jsonparser.Object)
	case '[':
		err = scan.check(data, jsonparser.Array)
	}
	if err != nil {
		return value, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, err
	}
	return value, nil
}

// nativeJSONFields tracks seen schema fields in one object or the first invalid array element.
//
// Example: identical names in different clear outcomes do not collide.
type nativeJSONFields struct {
	shape reflect.Type
	seen  uint64
	err   error
}

// check rejects duplicate assignments only along the typed wire schema.
//
// Example: a repeated outcome status cannot turn an unknown result into an acknowledgement.
func (f *nativeJSONFields) check(
	data []byte,
	kind jsonparser.ValueType,
) error {
	if f.shape.Kind() == reflect.Pointer {
		f.shape = f.shape.Elem()
	}

	// Leave unknown fields and mismatched shapes to the typed decoder.
	switch {
	case kind == jsonparser.Object && f.shape.Kind() == reflect.Struct:
		if f.shape.NumField() > nativeJSONFieldMaskBits {
			return fmt.Errorf("native stdio JSON schema %v exceeds %d fields", f.shape, nativeJSONFieldMaskBits)
		}
		return jsonparser.ObjectEach(data, f.checkField)
	case kind == jsonparser.Array && f.shape.Kind() == reflect.Slice:
		_, err := jsonparser.ArrayEach(data, f.checkElement)
		if err != nil {
			return err
		}
		return f.err
	}
	return nil
}

// checkField matches an unescaped key against direct JSON tags and marks its schema ordinal.
//
// Example: "status", "STATUS", and "\u017ftatus" address the same outcome field.
func (f *nativeJSONFields) checkField(
	key []byte,
	value []byte,
	kind jsonparser.ValueType,
	_ int,
) error {
	for i := range f.shape.NumField() {
		field := f.shape.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" || !bytes.EqualFold(key, []byte(name)) {
			continue
		}

		bit := uint64(1) << i
		if f.seen&bit != 0 {
			return fmt.Errorf("repeated native stdio JSON field %q", key)
		}

		f.seen |= bit
		nested := nativeJSONFields{shape: field.Type}
		return nested.check(value, kind)
	}
	return nil
}

// checkElement gives each element a fresh field-name scope and records the first failure.
//
// Example: independent outcome objects each contain their own status.
func (f *nativeJSONFields) checkElement(
	value []byte,
	kind jsonparser.ValueType,
	_ int,
	err error,
) {
	if f.err != nil {
		return
	}
	if err != nil {
		f.err = err
		return
	}
	nested := nativeJSONFields{shape: f.shape.Elem()}
	f.err = nested.check(value, kind)
}
