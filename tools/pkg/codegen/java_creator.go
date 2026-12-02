package codegen

import (
	"fmt"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
)

// javaCreatorListFraming maps a projected exact Java list to its runtime envelope.
//
// Example: dependencies use a typed list, while optional packages carry class names.
func javaCreatorListFraming(method string) string {
	switch method {
	case "typed_list":
		return "parcel.TypedCreatorList"
	case "named_parcelable_list":
		return "parcel.NamedCreatorList"
	case "value_parcelable_list":
		return "parcel.ValueCreatorList"
	default:
		return ""
	}
}

// emitJavaCreatorField declares an exact nominal edge separately from its envelope.
//
// Example: SharedLibraryInfo's declaring package is a pointer to VersionedPackage.
func emitJavaCreatorField(
	f *GoFile,
	wf parser.JavaWireField,
	resolver *TypeRefResolver,
	opts GenOptions,
) error {
	typ := resolveJavaWireGoType(resolver, wf.GoType)
	if typ == "" || opts.IncompleteCodecs[wf.GoType] {
		return fmt.Errorf("%s.%s lacks exact creator %s", opts.CurrentDef, wf.Name, wf.GoType)
	}
	if javaCreatorListFraming(wf.WriteMethod) != "" {
		typ = "[]*" + typ
	} else {
		typ = "*" + typ
	}
	f.P("\t%s %s", AIDLToGoName(wf.Name), typ)
	return nil
}

// emitJavaCreatorWrite writes an exact named or list envelope for a creator edge.
//
// Example: an absent named creator writes a null class string, not a typed marker.
func emitJavaCreatorWrite(
	f *GoFile,
	wf parser.JavaWireField,
) {
	field := AIDLToGoName(wf.Name)
	if framing := javaCreatorListFraming(wf.WriteMethod); framing != "" {
		f.P("\tif _err := parcel.WriteJavaCreatorList(ctx, p, %s, %q, s.%s); _err != nil { return _err }", framing, wf.GoType, field)
	} else {
		f.P("\tif _err := parcel.WriteNamedCreator(ctx, p, %q, s.%s); _err != nil { return _err }", wf.GoType, field)
	}
}

// emitJavaCreatorRead selects the exact declared creator before entering its body.
//
// Example: a VersionedPackage list cannot use an unrelated registered class.
func emitJavaCreatorRead(
	f *GoFile,
	wf parser.JavaWireField,
	resolver *TypeRefResolver,
) {
	typ := resolveJavaWireGoType(resolver, wf.GoType)
	field := AIDLToGoName(wf.Name)
	if framing := javaCreatorListFraming(wf.WriteMethod); framing != "" {
		f.P("\t{ _v, _e := parcel.ReadJavaCreatorList[%s](p, %s, %q); if _e != nil { return _e }; s.%s = _v }", typ, framing, wf.GoType, field)
	} else {
		f.P("\t{ _v, _e := parcel.ReadNamedCreator[%s](p, %q); if _e != nil { return _e }; s.%s = _v }", typ, wf.GoType, field)
	}
}
