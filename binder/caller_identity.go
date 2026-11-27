package binder

import "os"

// CallerIdentity holds the caller's identity, used to auto-fill
// identity parameters in AIDL proxy method calls.
type CallerIdentity struct {
	PackageName    string
	AttributionTag string
	UserID         int32
	PID            int32
	UID            int32
}

// rootUID and rootPackageName are Process.ROOT_UID and the package name
// AOSP attributes to it (AppOpsService.resolvePackageName, SettingsCmd).
const (
	rootUID         = 0
	rootPackageName = "root"
	shellPackage    = "com.android.shell"
)

// DefaultCallerIdentity returns the identity for the current process.
// UID 0 is attributed to the package "root", as AOSP does for root
// callers. Every other UID defaults to "com.android.shell", the package
// of the shell user (2000); callers should override PackageName for app
// contexts.
//
// Example: binder.NewProxyBinder(transport, binder.DefaultCallerIdentity(), handle).
func DefaultCallerIdentity() CallerIdentity {
	uid := int32(os.Getuid())
	packageName := shellPackage
	if uid == rootUID {
		packageName = rootPackageName
	}
	return CallerIdentity{
		PackageName:    packageName,
		AttributionTag: "",
		UserID:         0,
		PID:            int32(os.Getpid()),
		UID:            uid,
	}
}
