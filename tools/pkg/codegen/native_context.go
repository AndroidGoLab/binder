package codegen

import "github.com/AndroidGoLab/binder/tools/pkg/parser"

// methodNeedsNativeContext reports whether a method serializes a native parcelable.
func methodNeedsNativeContext(m *parser.MethodDecl, opts GenOptions) bool {
	// Built-in Binder and CharSequence types need a profile even without a registry.
	seen := make(map[string]bool)
	if typeNeedsNativeContext(m.ReturnType, opts, seen) {
		return true
	}
	for _, p := range m.Params {
		if typeNeedsNativeContext(p.Type, opts, seen) {
			return true
		}
	}
	return false
}

func typeNeedsNativeContext(ts *parser.TypeSpecifier, opts GenOptions, seen map[string]bool) bool {
	if ts == nil {
		return false
	}
	for _, arg := range ts.TypeArgs {
		if typeNeedsNativeContext(arg, opts, seen) {
			return true
		}
	}
	name := typeIdentityName(ts)
	if name == "IBinder" || name == "CharSequence" {
		return true
	}
	if opts.Registry == nil {
		return false
	}
	if _, primitive := aidlPrimitiveToGo[name]; primitive || name == "List" || name == "Map" {
		return false
	}
	if ts.Binding == nil {
		r := TypeRefResolver{Registry: opts.Registry, CurrentPkg: opts.CurrentPkg, CurrentDef: opts.CurrentDef}
		name = r.resolveUserQualifiedName(ts.Name)
	}
	if name == "" || seen[name] {
		return false
	}
	def, ok := opts.Registry.Lookup(name)
	if !ok {
		return false
	}
	seen[name] = true
	opts.CurrentPkg, _ = definitionParts(opts.Registry, name, def)
	opts.CurrentDef = name
	switch d := def.(type) {
	case *parser.InterfaceDecl:
		return true
	case *parser.ParcelableDecl:
		if d.NativeParcelable {
			return true
		}
		if len(d.JavaWireFormat) > 0 {
			return javaWireNeedsNativeContext(d.JavaWireFormat, opts, seen)
		}
		for _, f := range d.Fields {
			if typeNeedsNativeContext(f.Type, opts, seen) {
				return true
			}
		}
	case *parser.UnionDecl:
		for _, f := range d.Fields {
			if typeNeedsNativeContext(f.Type, opts, seen) {
				return true
			}
		}
	}
	return false
}

func javaWireNeedsNativeContext(fields []parser.JavaWireField, opts GenOptions, seen map[string]bool) bool {
	for _, f := range fields {
		if f.WriteMethod == "binder" || f.WriteMethod == "char_sequence" {
			return true
		}
		if _, gated := aconfigConditionFlag(f.Condition); gated {
			return true
		}
		if (f.WriteMethod == "delegate" || f.WriteMethod == "typed_object") && f.GoType != "" && typeNeedsNativeContext(&parser.TypeSpecifier{Name: f.GoType}, opts, seen) {
			return true
		}
		if javaWireNeedsNativeContext(f.Elements, opts, seen) {
			return true
		}
	}
	return false
}
