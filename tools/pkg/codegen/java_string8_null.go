package codegen

import "github.com/AndroidGoLab/binder/tools/pkg/parser"

// scalarString8Fields identifies existing value-shaped, nullable Java String8 slots.
//
// Example: ActivityInfo.Permission remains a string even when its wire value is null.
func scalarString8Fields(
	identity string,
	fields []parser.JavaWireField,
) map[string]bool {
	switch identity {
	case "android.content.pm.ActivityInfo", "android.content.pm.ApplicationInfo",
		"android.content.pm.SharedLibraryInfo", "android.content.pm.VersionedPackage":
	default:
		return nil
	}
	out := make(map[string]bool)
	for _, field := range fields {
		if field.WriteMethod == "string8" && !field.NullableString && field.Condition == "" && isValidGoFieldName(field.Name) {
			out[field.Name] = true
		}
	}
	return out
}

// emitScalarString8State emits a typed selector and value-owned null state access.
//
// Example: explicit empty clears a decoded null bit without changing the exported string.
func emitScalarString8State(
	f *GoFile,
	name string,
	wire []parser.JavaWireField,
	fields map[string]bool,
) {
	selector := name + "String8Field"
	f.P("// %s selects one nullable String8 field.", selector)
	f.P("//")
	f.P("// Example: inspect a decoded field without changing its public string value.")
	f.P("type %s uint8", selector)
	f.P("const (")
	for _, field := range wire {
		if fields[field.Name] {
			goName := AIDLToGoName(field.Name)
			f.P("// %s selects %s.", selector+goName, goName)
			f.P("//")
			f.P("// Example: use the selector with SetString8Value.")
			f.P("%s %s = iota", selector+goName, selector)
		}
	}
	f.P(")")
	f.P("// string8Field selects the public string backing a wire slot.")
	f.P("//")
	f.P("// Example: a selected field can be updated by SetString8Value.")
	f.P("func (s *%s) string8Field(field %s) *string {", name, selector)
	f.P("switch field {")
	for _, field := range wire {
		if fields[field.Name] {
			goName := AIDLToGoName(field.Name)
			f.P("case %s: return &s.%s", selector+goName, goName)
		}
	}
	f.P("default: panic(\"invalid %s\")", selector)
	f.P("}")
	f.P("}")
	f.P("// IsString8Null reports effective wire nullness for the selected field.")
	f.P("//")
	f.P("// Example: a direct nonempty string assignment takes precedence over decoded null.")
	f.P("func (s *%s) IsString8Null(field %s) bool {", name, selector)
	f.P("return *s.string8Field(field) == \"\" && s.string8Nulls[field/8]&(1<<(field%%8)) != 0")
	f.P("}")
	f.P("// SetString8Value sets the selected field and its wire null state.")
	f.P("// Use this method for explicit present-empty: assigning an empty string directly")
	f.P("// cannot distinguish unchanged decoded null from a request to clear it.")
	f.P("//")
	f.P("// Example: pass an empty string and false to write a present empty value.")
	f.P("func (s *%s) SetString8Value(", name)
	f.P("field %s,", selector)
	f.P("value string,")
	f.P("isNull bool,")
	f.P(") {")
	f.P("dst := s.string8Field(field)")
	f.P("if isNull { *dst = \"\"; s.string8Nulls[field/8] |= 1<<(field%%8); return }")
	f.P("*dst = value; s.string8Nulls[field/8] &^= 1<<(field%%8)")
	f.P("}")
	f.P("")
}
