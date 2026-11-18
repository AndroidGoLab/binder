package codegen

import "github.com/AndroidGoLab/binder/tools/pkg/spec"

// IncompleteParcelables classifies only source-verified selected layouts.
//
// Example: a selected LinkAddress is nominal, but a legacy unselected codec is untouched.
func IncompleteParcelables(packages []*spec.PackageSpec) map[string]bool {
	result := make(map[string]bool)
	for _, pkg := range packages {
		for _, decl := range pkg.Parcelables {
			if decl.ConfinedJavaCodec && !completeJavaLayout(decl) {
				result[pkg.AIDLPackage+"."+decl.Name] = true
			}
		}
	}
	return result
}

// completeJavaLayout checks exact emitter coverage, not just extraction success.
//
// Example: Network's single int32 is complete; a Bundle field is not.
func completeJavaLayout(decl spec.ParcelableSpec) bool {
	if len(decl.JavaWireNotes) != 0 || len(decl.JavaWireFormat) == 0 || len(decl.Fields) != 0 || decl.NativeParcelable {
		return false
	}
	for _, field := range decl.JavaWireFormat {
		if field.Condition != "" || field.DelegateType != "" || len(field.Elements) != 0 {
			return false
		}
		if !isValidGoFieldName(field.Name) && !(field.WriteMethod == "int32" && isJavaWireNumericLiteral(field.Name)) {
			return false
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
