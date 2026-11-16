package validate

import "github.com/AndroidGoLab/binder/tools/pkg/parser"

// BuiltinTypes maps AIDL built-in type names to their ResolvedType.
var BuiltinTypes = map[string]ResolvedType{
	"void":                 &VoidType{},
	"boolean":              &PrimitiveType{Name: "boolean"},
	"byte":                 &PrimitiveType{Name: "byte"},
	"char":                 &PrimitiveType{Name: "char"},
	"int":                  &PrimitiveType{Name: "int"},
	"long":                 &PrimitiveType{Name: "long"},
	"float":                &PrimitiveType{Name: "float"},
	"double":               &PrimitiveType{Name: "double"},
	"String":               &StringType{},
	"CharSequence":         &CharSequenceType{},
	"IBinder":              &BinderType{},
	"FileDescriptor":       &RawFileDescriptorType{},
	"ParcelFileDescriptor": &FileDescriptorType{},
	"ParcelableHolder":     &ParcelableHolderType{},
}

// IsBuiltin returns true if the type name is a built-in AIDL type.
func IsBuiltin(name string) bool {
	identity := parser.BuiltinTypeIdentity(name)
	return identity != "" && identity != "List" && identity != "Map"
}
