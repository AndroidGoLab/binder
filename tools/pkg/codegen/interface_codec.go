package codegen

import (
	"fmt"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
)

// NominalBitmapIdentity identifies the source-confined Bitmap value type.
//
// Example: Bitmap remains a value even when its native body is unsupported.
const NominalBitmapIdentity = "android.graphics.Bitmap"

// BitmapTypedNull permits null only on source-verified scalar occurrences.
//
// Example: an absent assist screenshot has a typed null marker.
func BitmapTypedNull(
	owner string,
	method string,
) bool {
	return (owner == "android.app.IAssistDataReceiver" && method == "onHandleAssistScreenshot") ||
		(owner == "android.app.IActivityTaskManager" && method == "getTaskDescriptionIcon")
}

// nominalBitmapValue reports scalar Bitmap occurrences without a nullable pointer.
//
// Example: a scalar Bitmap argument keeps its established Go value shape.
func nominalBitmapValue(
	ts *parser.TypeSpecifier,
	identity string,
	list bool,
) bool {
	return !list && identity == NominalBitmapIdentity && !hasAnnotation(ts.Annots, "nullable")
}

// incompleteInterfaceValue identifies an unsupported type inside an interface envelope.
//
// Example: a list of ProxyInfo uses the ProxyInfo classification.
func incompleteInterfaceValue(
	ts *parser.TypeSpecifier,
	opts GenOptions,
) (string, bool) {
	if ts == nil {
		return "", false
	}
	list := ts.IsArray || typeIdentityName(ts) == "List"
	if list {
		ts = elementTypeSpec(ts)
	}
	if ts == nil || !opts.IsIncompleteParcelable(ts) {
		return "", false
	}
	return typeIdentityName(ts), list
}

// terminalIncompleteBitmap reports a nominal Bitmap with no representable input or output.
//
// Example: SetUserIcon cannot supply a native Bitmap body or a typed null.
func terminalIncompleteBitmap(
	ts *parser.TypeSpecifier,
	opts GenOptions,
	identity string,
	list bool,
) bool {
	return nominalBitmapValue(ts, identity, list) && !BitmapTypedNull(opts.CurrentDef, opts.methodName)
}

// methodHasTerminalBitmapInput reports whether any request input lacks a wire form.
//
// Example: both a present Bitmap and NullBitmap fail for SetIcon.
func methodHasTerminalBitmapInput(
	m *parser.MethodDecl,
	opts GenOptions,
) bool {
	for _, param := range m.Params {
		if param.Direction == parser.DirectionOut {
			continue
		}
		identity, list := incompleteInterfaceValue(param.Type, opts)
		if terminalIncompleteBitmap(param.Type, opts, identity, list) {
			return true
		}
	}
	return false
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
) bool {
	identity, list := incompleteInterfaceValue(ts, opts)
	if identity == "" {
		return false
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
	ts *parser.TypeSpecifier,
	opts GenOptions,
	identity string,
	indent string,
	prefix string,
	list bool,
	condition string,
) {
	f.AddImport("fmt", "")
	if terminalIncompleteBitmap(ts, opts, identity, list) {
		message := fmt.Sprintf("return %sfmt.Errorf(%q, parcel.ErrIncompleteCodec)", prefix, identity+" "+value+": %w")
		if condition == "" {
			f.P("%s%s", indent, message)
			return
		}
		f.P("%sif %s { %s }", indent, condition, message)
		return
	}
	guard := value + " != nil"
	if list {
		guard = "len(" + value + ") != 0"
	}
	if nominalBitmapValue(ts, identity, list) {
		guard = "!" + value + ".IsNull()"
	}
	if condition != "" {
		guard = condition + " && " + guard
	}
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
	if identity == "" {
		return false
	}
	f.AddImport("fmt", "")
	if terminalIncompleteBitmap(ts, opts, identity, list) {
		f.P("%sreturn %sfmt.Errorf(%q, %s)", indent, prefix, identity+" "+value+": %w", sentinel)
		return true
	}
	goType := interfaceWireType(typeRef, ts, opts)
	if declare {
		f.P("%svar %s %s", indent, value, goType)
	}
	f.P("%s{", indent)
	f.P("%s\t_marker, _err := %s.ReadInt32(); if _err != nil { return %s_err }", indent, parcelVar, prefix)
	condition := "_marker != 0"
	if list {
		condition = "_marker != -1 && _marker != 0"
	}
	bitmap := nominalBitmapValue(ts, identity, list)
	f.P("%s\tif %s { return %sfmt.Errorf(%q, %s) }", indent, condition, prefix, identity+" "+value+": %w", sentinel)
	if list {
		f.P("%s\tif _marker == 0 { %s = %s{} }", indent, value, goType)
	}
	if bitmap {
		f.P("%s\t%s = %sNullBitmap()", indent, value, goType[:strings.LastIndexByte(goType, '.')+1])
	}
	f.P("%s}", indent)
	return true
}
