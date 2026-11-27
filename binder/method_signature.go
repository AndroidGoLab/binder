package binder

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// ErrSignatureMismatch reports a device method signature this build
// cannot marshal faithfully, e.g. a device-only parameter of a type with
// no AIDL default.
//
// Example: errors.Is(err, binder.ErrSignatureMismatch) after a proxy call.
var ErrSignatureMismatch = errors.New("binder: device method signature cannot be marshaled")

// ResolveMethodSignature returns the device's parameter type descriptor
// list (DEX format) for the given method. Returns nil if the backing
// transport does not support signature resolution or the signature is
// unknown.
//
// This is a convenience wrapper that extracts the VersionAwareTransport
// from the IBinder and delegates to its ResolveMethodSignature method.
func ResolveMethodSignature(
	b IBinder,
	ctx context.Context,
	descriptor string,
	method string,
) []string {
	if b == nil {
		return nil
	}
	t := b.Transport()
	if t == nil {
		return nil
	}
	return t.ResolveMethodSignature(ctx, descriptor, method)
}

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
	switch descriptor {
	case "Z", "B", "C", "S", "I":
		p.WriteInt32(0)
	case "F":
		p.WriteFloat32(0)
	case "J":
		p.WriteInt64(0)
	case "D":
		p.WriteFloat64(0)
	case "Ljava/lang/String;":
		p.WriteNullString16()
	case "Landroid/os/IBinder;":
		return p.WriteBinderReference(ctx, parcel.BinderReference{})
	default:
		return fmt.Errorf("%w: no default for device-only parameter type %q", ErrSignatureMismatch, descriptor)
	}
	return nil
}
