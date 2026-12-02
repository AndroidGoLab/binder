package codegen

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
)

// GenOptions holds optional parameters for code generation functions.
type GenOptions struct {
	windowConfigurationLeaf    bool
	windowConfigurationSkipped bool

	Registry            *resolver.TypeRegistry
	CurrentPkg          string // AIDL package of the type being generated
	CurrentDef          string // fully qualified name of the definition being generated (for nested type resolution)
	ImportGraph         *ImportGraph
	IncompleteCodecs    map[string]bool
	NativeScannerInputs NativeScannerInputs
	scannerInput        *parser.TypeSpecifier
	methodName          string
	scalarString8       map[string]bool
	// ArrayNilAsEmpty sends a nil non-@nullable array as empty (0) rather
	// than null (-1). True for interfaces served by NDK/C++ (server backend
	// native, or VintfStability) and for structured parcelable and union
	// fields, whose non-@nullable arrays promise non-null to readers in
	// every backend.
	ArrayNilAsEmpty bool
	// CompiledCodes lets a proxy fall back to its compiled transaction
	// codes when the device has no table for the descriptor. True only for
	// VintfStability interfaces, whose codes are frozen by versioned AIDL.
	CompiledCodes bool
	// CycleTypeCallback is called when a type is redirected to a "types"
	// sub-package to break an import cycle. The callback receives the
	// qualified AIDL name and the types sub-package AIDL name.
	CycleTypeCallback func(qualifiedName, typesPkg string)
}

// IsIncompleteParcelable identifies a confined nominal type by canonical binding.
//
// Example: android.net.LinkAddress is distinct from a radio parcelable with the same short name.
func (opts GenOptions) IsIncompleteParcelable(ref *parser.TypeSpecifier) bool {
	return ref != nil && opts.IncompleteCodecs[typeIdentityName(ref)]
}

// typeIdentityName returns the bound identity or the legacy source spelling.
//
// Example: a bound java.util.List reference returns List.
func typeIdentityName(ts *parser.TypeSpecifier) string {
	if ts.Binding != nil {
		if ts.Binding.Unresolved {
			return ""
		}
		return ts.Binding.Canonical
	}
	return ts.Name
}

// NormalizeTypeBindings resolves legacy references before semantic generation.
// Contextual identities are never replaced by a same-named registry entry.
//
// Example: an ambiguous legacy Item reports both candidate names.
func NormalizeTypeBindings(registry *resolver.TypeRegistry) error {
	if registry == nil {
		return fmt.Errorf("cannot normalize type references without a registry")
	}
	defs := registry.All()
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	sort.Strings(names)
	var errs []error
	pending := make(map[*parser.TypeSpecifier]*parser.TypeBinding)
	var visit func(string, *parser.TypeSpecifier, bool)
	// visit normalizes one reference and its recursively nested type arguments.
	//
	// Example: List<Item> visits Item before resolving List.
	visit = func(owner string, ts *parser.TypeSpecifier, allowHolder bool) {
		if ts == nil {
			return
		}
		for _, arg := range ts.TypeArgs {
			visit(owner, arg, false)
		}
		name := ts.Name
		if ts.Binding != nil {
			if err := ts.Binding.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid binding for %q: %w", owner, name, err))
				return
			}
			if ts.Binding.Unresolved || ts.Binding.Canonical == "" {
				errs = append(errs, fmt.Errorf("%s: unresolved type %q", owner, name))
				return
			}
			name = ts.Binding.Canonical
		}
		if builtin := parser.BuiltinTypeIdentity(name); builtin != "" {
			name = builtin
		}
		if name == "ParcelableHolder" {
			if !allowHolder || ts.IsArray || len(ts.TypeArgs) != 0 {
				errs = append(errs, fmt.Errorf("%s: ParcelableHolder requires a scalar parcelable field", owner))
				return
			}
			pending[ts] = &parser.TypeBinding{Canonical: name}
			return
		}
		if _, ok := aidlPrimitiveToGo[name]; ok || name == "List" || name == "Map" {
			if ts.Binding == nil || ts.Binding.Canonical != name {
				pending[ts] = &parser.TypeBinding{Canonical: name}
			}
			return
		}
		if ts.Binding != nil {
			if _, ok := defs[name]; !ok {
				errs = append(errs, fmt.Errorf("%s: unavailable type %q", owner, name))
				return
			}
			if pkg, relative, ok := registry.TypeBoundary(name); ok && pkg != "" {
				switch {
				case ts.Binding.Package == "":
					pending[ts] = &parser.TypeBinding{Canonical: name, Package: pkg, Type: relative}
				case ts.Binding.Package != pkg || ts.Binding.Type != relative:
					errs = append(errs, fmt.Errorf("%s: type %q has conflicting package/type boundary", owner, name))
				}
			}
			return
		}
		var candidates []string
		if _, ok := defs[name]; ok && strings.Contains(name, ".") {
			candidates = append(candidates, name)
		} else {
			for _, candidate := range names {
				if candidate == name || strings.HasSuffix(candidate, "."+name) {
					candidates = append(candidates, candidate)
				}
			}
		}
		if len(candidates) != 1 {
			errs = append(errs, fmt.Errorf("%s: cannot resolve legacy type %q (candidates: %s); regenerate from AIDL or supply explicit identity", owner, name, strings.Join(candidates, ", ")))
			return
		}
		binding := &parser.TypeBinding{Canonical: candidates[0]}
		if pkg, name, ok := registry.TypeBoundary(binding.Canonical); ok && pkg != "" {
			binding.Package, binding.Type = pkg, name
		}
		pending[ts] = binding
	}
	for _, name := range names {
		switch d := defs[name].(type) {
		case *parser.InterfaceDecl:
			for _, m := range d.Methods {
				visit(name, m.ReturnType, false)
				for _, p := range m.Params {
					visit(name, p.Type, false)
				}
			}
			for _, c := range d.Constants {
				visit(name, c.Type, false)
			}
		case *parser.ParcelableDecl:
			for _, f := range d.Fields {
				visit(name, f.Type, len(d.JavaWireFormat) == 0)
			}
			for _, c := range d.Constants {
				visit(name, c.Type, false)
			}
		case *parser.EnumDecl:
			visit(name, d.BackingType, false)
		case *parser.UnionDecl:
			for _, f := range d.Fields {
				visit(name, f.Type, false)
			}
			for _, c := range d.Constants {
				visit(name, c.Type, false)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for _, name := range names {
		iface, ok := defs[name].(*parser.InterfaceDecl)
		if !ok {
			continue
		}
		for _, method := range iface.Methods {
			for _, param := range method.Params {
				if param.Direction == parser.DirectionOut || param.Type == nil {
					continue
				}
				ts := *param.Type
				if binding := pending[param.Type]; binding != nil {
					ts.Binding = binding
				}
				if AIDLTypeToDexDescriptor(&ts, registry, "") == "" {
					errs = append(errs, fmt.Errorf("%s.%s: cannot determine DEX descriptor for parameter %q; supply an exact package/type boundary", name, method.MethodName, param.Type.Name))
				}
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for ts, binding := range pending {
		ts.Binding = binding
	}
	return nil
}

// marshalForType returns the MarshalInfo for a type, using the registry
// from options if available.
func marshalForType(
	ts *parser.TypeSpecifier,
	opts GenOptions,
) MarshalInfo {
	return MarshalForTypeWithRegistry(ts, opts.Registry, opts.CurrentPkg, opts.CurrentDef)
}

// marshalForTypeWithCycleCheck returns the MarshalInfo for a type,
// checking if the type is unresolvable or resolved to any.
// Such types cannot be marshaled/unmarshaled, so the expressions are empty.
//
// Cycle-broken parcelables that were redirected to a "types" sub-package
// are NOT treated as opaque — they have full marshal/unmarshal
// capabilities via the sub-package. Cycle-broken interfaces remain
// opaque because their proxy constructors only exist in the original
// package, not the types sub-package.
func marshalForTypeWithCycleCheck(
	ts *parser.TypeSpecifier,
	opts GenOptions,
	typeRef *TypeRefResolver,
) MarshalInfo {
	name := ts.Name
	if ts.Binding != nil {
		if ts.Binding.Unresolved || ts.Binding.Canonical == "" {
			return opaqueTypeMarshalInfo
		}
		name = ts.Binding.Canonical
		if _, builtin := aidlPrimitiveToGo[name]; !builtin && name != "List" && name != "Map" {
			if typeRef != nil && typeRef.Registry != nil {
				if _, ok := typeRef.Registry.Lookup(name); !ok {
					return opaqueTypeMarshalInfo
				}
			}
		}
	}
	if typeRef != nil {
		// If the type would resolve to any (unknown, forward-declared,
		// or cycle-broken without a types sub-package), it cannot be
		// marshaled/unmarshaled.
		if typeRef.isUnresolvableType(name) {
			return opaqueTypeMarshalInfo
		}
		// Check what the type actually resolves to in Go.
		// If it resolves to any, skip marshaling regardless of why.
		resolved := typeRef.GoTypeRef(ts)
		if isOpaqueGoType(resolved) {
			return opaqueTypeMarshalInfo
		}
	}
	return marshalForType(ts, opts)
}

// isOpaqueGoType returns true if the Go type string indicates an opaque
// type that cannot be marshaled (e.g. any, *any).
func isOpaqueGoType(goType string) bool {
	// Strip pointer and slice prefixes.
	t := goType
	for len(t) > 0 && (t[0] == '*' || t[0] == '[') {
		if t[0] == '[' {
			t = t[1:]
			if len(t) > 0 && t[0] == ']' {
				t = t[1:]
			}
			continue
		}
		t = t[1:]
	}
	return t == "any"
}

// opaqueTypeMarshalInfo is the marshal info for types that were resolved
// to any due to import cycles. These types cannot be marshaled/
// unmarshaled directly, so the expressions are empty (causing the
// generators to skip these fields).
var opaqueTypeMarshalInfo = MarshalInfo{}

// recursiveFields returns the set of struct fields that need pointer types
// to break recursive type definitions within the same package.
func (opts GenOptions) recursiveFields() *recursiveFieldSet {
	return detectRecursiveTypes(opts.Registry, opts.CurrentPkg)
}

// newTypeRefResolver creates a TypeRefResolver from the options and a GoFile.
// If no registry is available, returns nil.
func (opts GenOptions) newTypeRefResolver(goFile *GoFile) *TypeRefResolver {
	if opts.Registry == nil {
		return nil
	}
	r := NewTypeRefResolver(opts.Registry, opts.CurrentPkg, goFile)
	r.CurrentDef = opts.CurrentDef
	r.windowConfigurationLeaf = opts.windowConfigurationLeaf
	r.ImportGraph = opts.ImportGraph
	r.CycleTypeCallback = opts.CycleTypeCallback
	return r
}
