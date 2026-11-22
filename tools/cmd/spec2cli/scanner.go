package main

import (
	"github.com/AndroidGoLab/binder/tools/pkg/codegen"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

// scannerDescriptor identifies the interface whose binder is derived from a wificond client.
//
// Example: get-scan-results must not try to enumerate a top-level scanner registration.
const scannerDescriptor = "android.net.wifi.nl80211.IWifiScannerImpl"

// isRequiredScannerCLI identifies admitted scalar settings in the shared wire inventory.
//
// Example: a native PnoSettings is a required input, not a nullable Java settings flag.
func isRequiredScannerCLI(ref *spec.TypeRef) bool {
	return ref != nil && ref.Binding != nil && !ref.IsArray && len(ref.TypeArgs) == 0 &&
		!isIncompleteCLIScalar(ref) && codegen.RequiredNativeScannerSettings(ref.Binding.Canonical)
}
