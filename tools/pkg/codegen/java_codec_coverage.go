package codegen

import "github.com/AndroidGoLab/binder/tools/pkg/spec"

// IncompleteParcelables classifies only source-verified selected layouts.
//
// Example: a selected LinkAddress is nominal, but a legacy unselected codec is untouched.
func IncompleteParcelables(
	packages []*spec.PackageSpec,
	scannerInputs NativeScannerInputs,
) map[string]bool {
	result := make(map[string]bool)
	for _, pkg := range packages {
		for _, decl := range pkg.Parcelables {
			identity := pkg.AIDLPackage + "." + decl.Name
			if scannerInputs.hasBody(pkg.AIDLPackage, decl.Name) {
				continue
			}
			if decl.ConfinedJavaCodec && !completeJavaLayout(pkg.AIDLPackage, decl) {
				result[identity] = true
			}
		}
	}
	return result
}

// CompleteJavaParcelables lists identities whose modeled Java bodies are fully supported.
//
// Example: a legacy projection cannot discard an available complete codec.
func CompleteJavaParcelables(packages []*spec.PackageSpec) map[string]bool {
	result := make(map[string]bool)
	for _, pkg := range packages {
		for _, decl := range pkg.Parcelables {
			if decl.ConfinedJavaCodec && completeJavaLayout(pkg.AIDLPackage, decl) {
				result[pkg.AIDLPackage+"."+decl.Name] = true
			}
		}
	}
	return result
}

// RequiredDisplayModeArray identifies the exact source-bound primitive array slots.
//
// Example: Display.Mode's supported HDR types require a non-null int array;
// unrelated int arrays retain their existing projection.
func RequiredDisplayModeArray(
	pkg string,
	decl spec.ParcelableSpec,
	field string,
	kind string,
) bool {
	return pkg == "android.view" && decl.Name == "Display.Mode" && decl.ConfinedJavaCodec &&
		((field == "AlternativeRefreshRates" && kind == "float_array") ||
			(field == "SupportedHdrTypes" && kind == "int_array"))
}

// completeJavaLayout checks exact emitter coverage, not just extraction success.
//
// Example: Network's single int32 is complete; a Bundle field is not.
func completeJavaLayout(pkg string, decl spec.ParcelableSpec) bool {
	if len(decl.JavaWireNotes) != 0 || len(decl.JavaWireFormat) == 0 || len(decl.Fields) != 0 || decl.NativeParcelable {
		return false
	}
	for _, field := range decl.JavaWireFormat {
		if field.Condition != "" || field.DelegateType != "" || len(field.Elements) != 0 {
			return false
		}
		if !isValidGoFieldName(field.Name) && (field.WriteMethod != "int32" || !isJavaWireNumericLiteral(field.Name)) {
			return false
		}
		if RequiredDisplayModeArray(pkg, decl, field.Name, field.WriteMethod) {
			continue
		}
		if _, covered := javaWireMethodMap[field.WriteMethod]; !covered {
			return false
		}
		switch field.WriteMethod {
		case "int32", "int64", "bool", "float32", "float64", "string8", "string16":
		default:
			return false
		}
	}
	return true
}
