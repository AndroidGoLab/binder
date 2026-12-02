package codegen

import (
	"fmt"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
)

// mapReadSite selects the existing wire codec for a map entry's enclosing context.
//
// Example: a reply can resolve a binder reference to the generated interface proxy.
type mapReadSite uint8

const (
	mapReadRequest mapReadSite = iota
	mapReadReply
	mapReadField
)

// mapCodecKey reuses the same generated adapter at repeated reads of a wire shape.
//
// Example: a mapped and a compiled reply read the same inout field with one adapter.
type mapCodecKey struct {
	spec *parser.TypeSpecifier
	site mapReadSite
}

// emitOwningMapRead uses Parcel's typed map operation for a supported owning shape.
// The caller emits count and null framing; a false result leaves the inert or opaque path unchanged.
//
// Example: a structured field reads its FD-valued entries under the enclosing body scope.
func emitOwningMapRead(
	f *GoFile,
	ts *parser.TypeSpecifier,
	site mapReadSite,
	opts GenOptions,
	typeRef *TypeRefResolver,
	parcelVar string,
	dest string,
	count string,
	indent string,
	errReturn string,
) bool {
	key, value := mapKeyTypeSpec(ts), mapValTypeSpec(ts)
	if !decodeTypeMayOwnFD(key) && !decodeTypeMayOwnFD(value) {
		return false
	}
	keyInfo := marshalForTypeWithCycleCheck(key, opts, typeRef)
	valueInfo := marshalForTypeWithCycleCheck(value, opts, typeRef)
	if keyInfo.ReadExpr == "" && !isCollectionMapElement(key) ||
		valueInfo.ReadExpr == "" && !isCollectionMapElement(value) {
		return false
	}

	cacheKey := mapCodecKey{spec: ts, site: site}
	name := f.mapCodecs[cacheKey]
	if name == "" {
		if f.mapCodecDecls == nil {
			f.mapCodecDecls = &GoFile{Imports: f.Imports}
			f.mapCodecs = make(map[mapCodecKey]string)
		}
		name = fmt.Sprintf("_decode%sMap%d", f.mapCodecOwner, len(f.mapCodecs))
		f.mapCodecs[cacheKey] = name
		decls := f.mapCodecDecls
		decls.P("// %s supplies the existing key and value wire codecs to Parcel.", name)
		decls.P("//")
		decls.P("// Example: replace a duplicate entry without publishing its old descriptor.")
		decls.P("type %s struct{}", name)
		decls.P("")
		keyGoType, valueGoType := "any", "any"
		if len(ts.TypeArgs) >= 2 {
			keyGoType, valueGoType = resolveTypeRef(typeRef, key), resolveTypeRef(typeRef, value)
		}
		emitMapEntryReader(decls, name, "ReadKey", keyGoType, key, keyInfo, site, opts, typeRef)
		emitMapEntryReader(decls, name, "ReadValue", valueGoType, value, valueInfo, site, opts, typeRef)
	}
	f.P("%s%s, _err = parcel.ReadTypedMapEntries(%s, int(%s), %s{})", indent, dest, parcelVar, count, name)
	f.P("%sif _err != nil { %s }", indent, errReturn)
	return true
}

// isCollectionMapElement recognizes map-entry array and list framing.
//
// Example: int[] needs the entry array reader even without a scalar read expression.
func isCollectionMapElement(ts *parser.TypeSpecifier) bool {
	return ts.IsArray || typeIdentityName(ts) == "List"
}

// emitMapEntryReader writes one method of a generated typed map adapter.
//
// Example: read a PFD value using the same scoped reader as a scalar argument.
func emitMapEntryReader(
	f *GoFile,
	codec string,
	method string,
	result string,
	ts *parser.TypeSpecifier,
	info MarshalInfo,
	site mapReadSite,
	opts GenOptions,
	typeRef *TypeRefResolver,
) {
	f.P("// %s decodes one map component provisionally.", method)
	f.P("//")
	f.P("// Example: a rejected entry leaves its descriptor with the enclosing decode.")
	f.P("func (%s) %s(p *parcel.Parcel) (%s, error) {", codec, method, result)
	f.P("\tvar _zero %s", result)
	const errReturn = "return _zero, _err"
	if isCollectionMapElement(ts) {
		writeMapReadArrayElem(f, ts, "_value", "\t", opts, typeRef, "p", errReturn)
	} else {
		expr := scopedFDReadExpr(ts, strings.ReplaceAll(info.ReadExpr, "_reply", "p"), "p")
		switch site {
		case mapReadRequest, mapReadField:
			writeMapReadSimpleElem(f, info, expr, ts, "_value", "\t", typeRef, "p", "item", errReturn)
		case mapReadReply:
			writeMapReadElem(f, info, expr, ts, "_value", "\t", typeRef, "p", "item", errReturn)
		}
	}
	f.P("\treturn _value, nil")
	f.P("}")
	f.P("")
}
