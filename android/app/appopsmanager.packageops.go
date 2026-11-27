package app

import (
	"github.com/AndroidGoLab/binder/android/app/types"
)

// AppOpsManagerPackageOps is android.app.AppOpsManager.PackageOps; its codec
// lives in android/app/types so split packages share one type.
type AppOpsManagerPackageOps = types.AppOpsManagerPackageOps

// AppOpsManagerPackageOpsEntry is one AppOpsManager.OpEntry of a PackageOps.
type AppOpsManagerPackageOpsEntry = types.AppOpsManagerPackageOpsEntry
