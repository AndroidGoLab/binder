package binder

import "context"

// APILevelAndroid10 is the Android platform API level for Android 10.
//
// Example: select the legacy service manager wire format.
const APILevelAndroid10 = 29

// VersionAwareTransport resolves methods and exposes the target's API level.
//
// Example: load transaction metadata for a target before writing a request.
type VersionAwareTransport interface {
	Transport
	MethodResolver

	// ResolveCode projects the transaction code from ResolveMethod and preserves its errors.
	//
	// Example: select a code for a caller that owns its request layout.
	ResolveCode(
		ctx context.Context,
		descriptor string,
		method string,
	) (TransactionCode, error)

	// APILevel returns the detected Android API level of the device
	// (e.g., 35 for Android 15, 36 for Android 16). Returns 0 if
	// the API level is unknown.
	//
	// Example: select legacy interface-token framing on API 29.
	APILevel() int
}
