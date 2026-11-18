package codegen

import "github.com/AndroidGoLab/binder/tools/pkg/parser"

// incompleteInterfaceValue identifies an unsupported type inside an interface envelope.
//
// Example: a list of ProxyInfo uses the ProxyInfo classification.
func incompleteInterfaceValue(ts *parser.TypeSpecifier, opts GenOptions) (string, bool) {
 if ts == nil { return "", false }
 list := ts.IsArray || typeIdentityName(ts) == "List"
 if list { ts = elementTypeSpec(ts) }
 if ts == nil || !opts.IsIncompleteParcelable(ts) { return "", false }
 return typeIdentityName(ts), list
}

// codecErrorPrefix supplies any result required by a proxy's error return.
//
// Example: a getter returns its zero result before the codec error.
func codecErrorPrefix(hasReturn bool) string {
 if hasReturn { return "_result, " }
 return ""
}

// emitIncompleteWrite writes only representable null and empty envelopes.
//
// Example: a nil ProxyInfo writes a Java null marker.
func emitIncompleteWrite(
 f *GoFile,
 ts *parser.TypeSpecifier,
 opts GenOptions,
 value string,
 parcelVar string,
 indent string,
 prefix string,
) bool {
 identity, list := incompleteInterfaceValue(ts, opts)
 if identity == "" { return false }
 if parcelVar == "_reply" {
  emitIncompleteGuard(f, value, identity, indent, prefix, list)
 }
 if list {
  f.P("%sif %s == nil { %s.WriteInt32(-1) } else { %s.WriteInt32(0) }", indent, value, parcelVar, parcelVar)
 } else {
  f.P("%s%s.WriteInt32(0)", indent, parcelVar)
 }
 return true
}

// emitIncompleteGuard rejects unsupported input before performing an operation.
//
// Example: a non-null ProxyInfo must not reach a transaction.
func emitIncompleteGuard(
 f *GoFile,
 value string,
 identity string,
 indent string,
 prefix string,
 list bool,
) {
 f.AddImport("fmt", "")
 guard := value + " != nil"
 if list { guard = "len(" + value + ") != 0" }
 f.P("%sif %s { return %sfmt.Errorf(%q, parcel.ErrIncompleteCodec) }", indent, guard, prefix, identity+" "+value+": %w")
}

// emitIncompleteRead rejects a present value without consuming its unknown body.
//
// Example: a stub dispatches a null argument, but not an undecoded parcelable.
func emitIncompleteRead(
 f *GoFile,
 ts *parser.TypeSpecifier,
 opts GenOptions,
 typeRef *TypeRefResolver,
 value string,
 parcelVar string,
 indent string,
 prefix string,
 sentinel string,
 declare bool,
) bool {
 identity, list := incompleteInterfaceValue(ts, opts)
 if identity == "" { return false }
 f.AddImport("fmt", "")
 goType := interfaceWireType(typeRef, ts, opts)
 if declare { f.P("%svar %s %s", indent, value, goType) }
 f.P("%s{", indent)
 f.P("%s\t_marker, _err := %s.ReadInt32(); if _err != nil { return %s_err }", indent, parcelVar, prefix)
 condition := "_marker != 0"
 if list { condition = "_marker != -1 && _marker != 0" }
 f.P("%s\tif %s { return %sfmt.Errorf(%q, %s) }", indent, condition, prefix, identity+" "+value+": %w", sentinel)
 if list { f.P("%s\tif _marker == 0 { %s = %s{} }", indent, value, goType) }
 f.P("%s}", indent)
 return true
}
