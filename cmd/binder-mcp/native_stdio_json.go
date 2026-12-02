//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/buger/jsonparser"
)

// nativeJSONContainerDepth bounds the structural depth of the fixed stdio messages.
//
// Example: a clear response contains an object, its outcomes array, and outcome objects.
const nativeJSONContainerDepth = 3

// decodeNativeReadJSON checks one bounded stdio message before decoding its typed fields.
//
// Example: equivalent repeat keys, unknown fields, and trailing replies are protocol failures.
func decodeNativeReadJSON[T any](
	reader io.Reader,
	limit int,
) (T, error) {
	var value T
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if err != nil {
		return value, err
	}
	if len(data) > limit {
		return value, fmt.Errorf("native read message exceeds %d bytes", limit)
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
	scan := nativeJSONFields{remaining: nativeJSONContainerDepth}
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

// nativeJSONFields tracks names within one object or the first invalid array element.
//
// Example: identical names in different clear outcomes do not collide.
type nativeJSONFields struct {
	keys      map[string]struct{}
	err       error
	remaining int
}

// check rejects duplicate effective assignments in this container and its children.
//
// Example: a repeated outcome status cannot turn an unknown result into an acknowledgement.
func (f *nativeJSONFields) check(
	data []byte,
	kind jsonparser.ValueType,
) error {
	switch kind {
	case jsonparser.Object, jsonparser.Array:
		if f.remaining == 0 {
			return fmt.Errorf("native stdio JSON nesting exceeds %d containers", nativeJSONContainerDepth)
		}
	default:
		return nil
	}
	switch kind {
	case jsonparser.Object:
		f.keys = make(map[string]struct{})
		return jsonparser.ObjectEach(data, f.checkField)
	case jsonparser.Array:
		_, err := jsonparser.ArrayEach(data, f.checkElement)
		if err != nil {
			return err
		}
		return f.err
	}
	return nil
}

// checkField folds an already unescaped key exactly as the typed decoder matches fields.
//
// Example: "status", "STATUS", and "\u017ftatus" address the same outcome field.
func (f *nativeJSONFields) checkField(
	key []byte,
	value []byte,
	kind jsonparser.ValueType,
	_ int,
) error {
	folded := strings.Map(foldNativeJSONRune, string(key))
	if _, present := f.keys[folded]; present {
		return fmt.Errorf("repeated native stdio JSON field %q", key)
	}
	f.keys[folded] = struct{}{}
	nested := nativeJSONFields{remaining: f.remaining - 1}
	return nested.check(value, kind)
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
	nested := nativeJSONFields{remaining: f.remaining - 1}
	f.err = nested.check(value, kind)
}

// foldNativeJSONRune returns the least rune in the encoding/json case-fold class.
//
// Example: ASCII S and Unicode long s fold to the same effective decoder key.
func foldNativeJSONRune(r rune) rune {
	for {
		next := unicode.SimpleFold(r)
		if next <= r {
			return next
		}
		r = next
	}
}
