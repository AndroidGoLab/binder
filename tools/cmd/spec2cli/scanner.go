package main

import "github.com/AndroidGoLab/binder/tools/pkg/codegen"

// bindScannerCLIInput preserves the validated native settings reference in the CLI projection.
//
// Example: Scan receives --scan-settings as required JSON; unrelated settings values do not.
func bindScannerCLIInput(
	method *methodInfo,
	interfaceIdentity string,
	methodName string,
	inputs codegen.NativeScannerInputs,
) {
	if interfaceIdentity != codegen.NativeScannerDescriptor || len(method.Params) != 1 {
		return
	}
	param := &method.Params[0]
	if param.Ref == nil || param.Ref.Binding == nil ||
		!inputs.Required(interfaceIdentity, methodName, 0, param.Ref.Binding.Canonical) {
		return
	}
	param.Type = "*" + param.Type
	param.RequiredScannerSettings = true
}
