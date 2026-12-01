package binder

import "context"

// APILevelAndroid10 is the Android platform API level for Android 10.
//
// Example: select the legacy service manager wire format.
const APILevelAndroid10 = 29

// VersionAwareTransport extends Transport with version-aware
// transaction code resolution. Implemented by versionaware.Transport.
type VersionAwareTransport interface {
	Transport
	MethodResolver

	// ResolveCode maps an AIDL interface descriptor and method name
	// to the correct TransactionCode for the target device.
	// Returns an error if the method does not exist on the device's
	// API level/revision. The error wraps ErrUnknownDescriptor when no
	// source on the device defines the descriptor at all; the caller
	// decides whether compiled codes apply (ResolveCodeOrCompiled).
	ResolveCode(
		ctx context.Context,
		descriptor string,
		method string,
	) (TransactionCode, error)

	// APILevel returns the detected Android API level of the device
	// (e.g., 35 for Android 15, 36 for Android 16). Returns 0 if
	// the API level is unknown.
	APILevel() int
}
