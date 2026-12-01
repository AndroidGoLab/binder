package binder

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/AndroidGoLab/binder/parcel"
)

// ErrSignatureMismatch reports a device method signature this build
// cannot marshal faithfully, e.g. a device-only parameter of a type with
// no AIDL default.
//
// Example: errors.Is(err, binder.ErrSignatureMismatch) after a proxy call.
var ErrSignatureMismatch = errors.New("binder: device method signature cannot be marshaled")

// MatchParamsToSignature determines which compiled parameters to write
// and in what order, given the device's expected method signature.
//
// compiledDescs is the DEX type descriptor for each compiled parameter
// (in the order the proxy method declares them). deviceSig is the
// device's expected parameter type descriptors.
//
// Returns a slice of compiled parameter indices in device order.
// Each element is an index into compiledDescs. A device-expected type
// with no match among compiled params is -1; the caller writes its
// default with WriteDeviceOnlyDefault.
//
// The matching is greedy left-to-right: for each device param type,
// the first unused compiled param with that type is selected. This
// handles the common case where params are added or removed between
// API levels but the relative order of shared types is preserved.
func MatchParamsToSignature(
	compiledDescs []string,
	deviceSig []string,
) []int {
	result := make([]int, len(deviceSig))
	used := make([]bool, len(compiledDescs))

	for di, devType := range deviceSig {
		found := false
		for ci, compType := range compiledDescs {
			if !used[ci] && compType == devType {
				result[di] = ci
				used[ci] = true
				found = true
				break
			}
		}
		if !found {
			result[di] = -1
		}
	}

	return result
}

// SignatureMatches returns true if the compiled parameter descriptors
// match the device signature exactly (same length, same types in order).
// When true, the proxy can write all params normally without adaptation.
func SignatureMatches(
	compiledDescs []string,
	deviceSig []string,
) bool {
	if len(compiledDescs) != len(deviceSig) {
		return false
	}
	for i := range compiledDescs {
		if compiledDescs[i] != deviceSig[i] {
			return false
		}
	}
	return true
}

// PlanMethodParameters validates a target parameter layout before request creation.
// Nil means no adaptation; a non-nil empty map deliberately writes no parameters.
//
// Example: resolve a runtime signature and reject ambiguous same-type slots before registering Binder arguments.
func PlanMethodParameters(
	compiled []string,
	target []string,
	exact bool,
) ([]int, error) {
	if target == nil {
		return nil, nil
	}
	if slices.Contains(compiled, "") {
		return nil, fmt.Errorf("%w: compiled parameter identity is unavailable", ErrSignatureMismatch)
	}
	if SignatureMatches(compiled, target) {
		return nil, nil
	}
	if exact {
		return nil, fmt.Errorf("%w: expected %v, target declares %v", ErrSignatureMismatch, compiled, target)
	}

	positions := make(map[string]int, len(compiled))
	for i, descriptor := range compiled {
		if _, repeated := positions[descriptor]; repeated {
			positions[descriptor] = -1
			continue
		}
		positions[descriptor] = i
	}
	plan := make([]int, len(target))
	used := make([]bool, len(compiled))
	for i, descriptor := range target {
		index, known := positions[descriptor]
		switch {
		case !known:
			if deviceOnlyDefault(descriptor) == noDeviceDefault {
				return nil, fmt.Errorf("%w: no default for device-only parameter %d of type %q", ErrSignatureMismatch, i, descriptor)
			}
			plan[i] = -1
		case index < 0 || used[index]:
			return nil, fmt.Errorf("%w: ambiguous device slot %d of type %q", ErrSignatureMismatch, i, descriptor)
		default:
			plan[i] = index
			used[index] = true
		}
	}
	return plan, nil
}

// deviceDefault is a representable default for a device-only AIDL in parameter.
//
// Example: use the same classification to validate and write a boolean zero.
type deviceDefault uint8

const (
	// noDeviceDefault denotes an unknown wire representation.
	//
	// Example: an extra parcelable cannot be defaulted from its descriptor alone.
	noDeviceDefault deviceDefault = iota
	// int32DeviceDefault writes a zero from the AIDL int32 wire domain.
	//
	// Example: false for a device-only boolean.
	int32DeviceDefault
	// float32DeviceDefault writes a zero single-precision value.
	//
	// Example: an additional float setting.
	float32DeviceDefault
	// int64DeviceDefault writes a zero int64 value.
	//
	// Example: an additional long argument.
	int64DeviceDefault
	// float64DeviceDefault writes a zero double-precision value.
	//
	// Example: an additional double setting.
	float64DeviceDefault
	// stringDeviceDefault writes a null UTF-16 string.
	//
	// Example: a default device-only diagnostic tag.
	stringDeviceDefault
	// binderDeviceDefault writes a null Binder reference.
	//
	// Example: the device-only argument carries no interface.
	binderDeviceDefault
)

// deviceOnlyDefault classifies descriptors allowed in a changed parameter layout.
//
// Example: validate a String default before serializing any preceding arguments.
func deviceOnlyDefault(descriptor string) deviceDefault {
	switch descriptor {
	case "Z", "B", "C", "S", "I":
		return int32DeviceDefault
	case "F":
		return float32DeviceDefault
	case "J":
		return int64DeviceDefault
	case "D":
		return float64DeviceDefault
	case "Ljava/lang/String;":
		return stringDeviceDefault
	case "Landroid/os/IBinder;":
		return binderDeviceDefault
	default:
		return noDeviceDefault
	}
}

// WriteDeviceOnlyDefault writes the default value for a parameter the
// device signature has but this build does not compile, given its DEX
// descriptor. Only the types AIDL marshals by value as "in" have one:
// primitives (zero), String (null) and IBinder (null). Any other
// descriptor returns an error wrapping ErrSignatureMismatch and writes
// nothing, since a made-up value would be misread by the device.
//
// Example: a newer device added an int flag to a method we call.
func WriteDeviceOnlyDefault(
	ctx context.Context,
	p *parcel.Parcel,
	descriptor string,
) error {
	switch deviceOnlyDefault(descriptor) {
	case int32DeviceDefault:
		p.WriteInt32(0)
	case float32DeviceDefault:
		p.WriteFloat32(0)
	case int64DeviceDefault:
		p.WriteInt64(0)
	case float64DeviceDefault:
		p.WriteFloat64(0)
	case stringDeviceDefault:
		p.WriteNullString16()
	case binderDeviceDefault:
		return p.WriteBinderReference(ctx, parcel.BinderReference{})
	default:
		return fmt.Errorf("%w: no default for device-only parameter type %q", ErrSignatureMismatch, descriptor)
	}
	return nil
}
