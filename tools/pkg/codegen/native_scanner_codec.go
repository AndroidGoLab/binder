package codegen

import "github.com/AndroidGoLab/binder/tools/pkg/parser"

// scannerPackage is the AIDL owner of the wificond scanner's native parcelables.
//
// Example: an unrelated SingleScanSettings with the same short name remains untouched.
const scannerPackage = "android.net.wifi.nl80211"

// RequiredNativeScannerSettings identifies the native input roots, not their nested bodies.
//
// Example: Scan requires one SingleScanSettings, whereas a ChannelSettings is only a nested body.
func RequiredNativeScannerSettings(identity string) bool {
	switch identity {
	case scannerPackage + ".SingleScanSettings", scannerPackage + ".PnoSettings":
		return true
	default:
		return false
	}
}

// hasNativeScannerCodec identifies the exact codecs supplied by native_impls for wificond.
//
// Example: the native PnoNetwork body takes precedence over nominal Java extraction.
func hasNativeScannerCodec(identity string) bool {
	switch identity {
	case scannerPackage + ".ChannelSettings", scannerPackage + ".HiddenNetwork", scannerPackage + ".PnoNetwork":
		return true
	default:
		return RequiredNativeScannerSettings(identity)
	}
}

// requiredScannerInput selects a source-backed native input in the scanner package.
//
// Example: an incomplete settings declaration still takes the fail-closed nominal route.
func requiredScannerInput(
	ts *parser.TypeSpecifier,
	opts GenOptions,
) bool {
	return ts != nil && opts.CurrentPkg == scannerPackage && !ts.IsArray && len(ts.TypeArgs) == 0 &&
		RequiredNativeScannerSettings(typeIdentityName(ts)) && !opts.IsIncompleteParcelable(ts)
}
