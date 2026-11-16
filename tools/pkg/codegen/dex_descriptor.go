package codegen

import (
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
)

// aidlPrimitiveToDex maps AIDL primitive type names to their DEX
// type descriptors. These are the same as Java primitive descriptors.
var aidlPrimitiveToDex = map[string]string{
	"boolean": "Z",
	"byte":    "B",
	"char":    "C",
	"short":   "S",
	"int":     "I",
	"long":    "J",
	"float":   "F",
	"double":  "D",
	"void":    "V",
}

// aidlKnownToDex maps well-known AIDL types (that don't need registry
// lookup) to their DEX type descriptors.
var aidlKnownToDex = map[string]string{
	"String":               "Ljava/lang/String;",
	"CharSequence":         "Ljava/lang/CharSequence;",
	"IBinder":              "Landroid/os/IBinder;",
	"ParcelFileDescriptor": "Landroid/os/ParcelFileDescriptor;",
	"FileDescriptor":       "Ljava/io/FileDescriptor;",
}

// AIDLTypeToDexDescriptor converts an AIDL type specifier to its DEX
// type descriptor string. Uses the type registry to resolve short names
// to fully qualified names.
//
// Returns empty string if the type cannot be resolved.
func AIDLTypeToDexDescriptor(
	ts *parser.TypeSpecifier,
	registry *resolver.TypeRegistry,
	currentPkg string,
) string {
	if ts == nil {
		return ""
	}

	name := ts.Name
	if ts.Binding != nil {
		if ts.Binding.Unresolved {
			return ""
		}
		name = ts.Binding.Canonical
	}

	// Array types: prepend "[" to the element descriptor.
	if ts.IsArray {
		elemTS := &parser.TypeSpecifier{
			Name:     ts.Name,
			Binding:  ts.Binding,
			TypeArgs: ts.TypeArgs,
		}
		elemDesc := AIDLTypeToDexDescriptor(elemTS, registry, currentPkg)
		if elemDesc == "" {
			return ""
		}
		return "[" + elemDesc
	}

	// List<T> maps to Ljava/util/List; in DEX (generic erasure).
	if name == "List" {
		return "Ljava/util/List;"
	}

	// Map<K,V> maps to Ljava/util/Map;.
	if name == "Map" {
		return "Ljava/util/Map;"
	}

	// Primitives.
	if desc, ok := aidlPrimitiveToDex[name]; ok {
		return desc
	}

	// Well-known types.
	if desc, ok := aidlKnownToDex[name]; ok {
		return desc
	}

	// Try to resolve via the type registry.
	qualifiedName := name
	if ts.Binding == nil {
		qualifiedName = resolveQualifiedName(name, registry, currentPkg)
	}
	if qualifiedName == "" {
		return ""
	}
	if ts.Binding != nil {
		if registry == nil {
			return ""
		}
		if _, ok := registry.Lookup(qualifiedName); !ok {
			return ""
		}
	}

	// Enums in AIDL are serialized as their backing type (int, long, etc.),
	// not as object references. In DEX, an enum parameter appears as "I"
	// (int), not "Landroid/system/keystore2/Domain;". Check the registry
	// and return the backing type descriptor for enums.
	if registry != nil {
		if def, ok := registry.Lookup(qualifiedName); ok {
			if enumDecl, isEnum := def.(*parser.EnumDecl); isEnum {
				backingType := "int"
				if enumDecl.BackingType != nil {
					backingType = enumDecl.BackingType.Name
				}
				if desc, ok := aidlPrimitiveToDex[backingType]; ok {
					return desc
				}
			}
		}
	}
	if ts.Binding != nil {
		if ts.Binding.Package == "" || ts.Binding.Type == "" {
			return ""
		}
		return "L" + strings.ReplaceAll(ts.Binding.Package, ".", "/") + "/" + strings.ReplaceAll(ts.Binding.Type, ".", "$") + ";"
	}
	if registry != nil {
		if def, ok := registry.Lookup(qualifiedName); ok {
			typeName := def.GetName()
			if strings.Contains(typeName, ".") && strings.HasSuffix(qualifiedName, "."+typeName) {
				pkg := strings.TrimSuffix(qualifiedName, "."+typeName)
				return "L" + strings.ReplaceAll(pkg, ".", "/") + "/" + strings.ReplaceAll(typeName, ".", "$") + ";"
			}
		}
	}

	// Convert dot-separated qualified name to DEX descriptor:
	// "android.content.AttributionSource" → "Landroid/content/AttributionSource;"
	return "L" + strings.ReplaceAll(qualifiedName, ".", "/") + ";"
}

// resolveQualifiedName resolves a type name to its fully qualified
// AIDL name. If the name already contains dots, it is assumed to be
// fully qualified. Otherwise, the registry is consulted.
func resolveQualifiedName(
	name string,
	registry *resolver.TypeRegistry,
	currentPkg string,
) string {
	// Already fully qualified.
	if strings.Contains(name, ".") {
		return name
	}

	if registry == nil {
		return ""
	}

	// Try current package first: "android.bluetooth" + "." + "IBluetoothGattCallback".
	if currentPkg != "" {
		candidate := currentPkg + "." + name
		if _, ok := registry.Lookup(candidate); ok {
			return candidate
		}
	}

	// Fall back to short-name lookup.
	qualifiedName, _, ok := registry.LookupQualifiedByShortName(name)
	if ok {
		return qualifiedName
	}

	return ""
}
