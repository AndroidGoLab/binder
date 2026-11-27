package codegen

import (
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
)

func TestMethodNativeContextReachability(t *testing.T) {
	registry := resolver.NewTypeRegistry()
	registry.Register("example.FutureNative", &parser.ParcelableDecl{ParcName: "FutureNative", NativeParcelable: true})
	registry.Register("example.Inner", &parser.ParcelableDecl{ParcName: "Inner", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "FutureNative"}}}})
	registry.Register("example.Choice", &parser.UnionDecl{UnionName: "Choice", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "example.Inner"}}}})
	registry.Register("example.CycleA", &parser.ParcelableDecl{ParcName: "CycleA", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "CycleB"}}}})
	registry.Register("example.CycleB", &parser.ParcelableDecl{ParcName: "CycleB", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "CycleA"}}, {Type: &parser.TypeSpecifier{Name: "FutureNative"}}}})
	registry.Register("example.Java", &parser.ParcelableDecl{ParcName: "Java", JavaWireFormat: []parser.JavaWireField{{WriteMethod: "repeated", Elements: []parser.JavaWireField{{WriteMethod: "delegate", GoType: "example.FutureNative"}}}}})
	registry.Register("example.JavaOverride", &parser.ParcelableDecl{ParcName: "JavaOverride", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "FutureNative"}}}, JavaWireFormat: []parser.JavaWireField{{WriteMethod: "int32"}}})
	registry.Register("example.JavaTyped", &parser.ParcelableDecl{ParcName: "JavaTyped", JavaWireFormat: []parser.JavaWireField{{WriteMethod: "typed_object", GoType: "example.FutureNative"}}})
	registry.Register("example.EmptyJava", &parser.ParcelableDecl{ParcName: "EmptyJava", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "FutureNative"}}}, JavaWireFormat: []parser.JavaWireField{}})
	registry.Register("example.JavaDelegate", &parser.ParcelableDecl{ParcName: "JavaDelegate", JavaWireFormat: []parser.JavaWireField{{WriteMethod: "delegate", GoType: "example.FutureNative"}}})
	registry.Register("example.ISeparate", &parser.InterfaceDecl{IntfName: "ISeparate", Methods: []*parser.MethodDecl{{ReturnType: &parser.TypeSpecifier{Name: "FutureNative"}}}})
	registry.Register("example.IPlain", &parser.InterfaceDecl{IntfName: "IPlain"})
	registry.Register("example.RepeatedText", &parser.ParcelableDecl{ParcName: "RepeatedText", JavaWireFormat: []parser.JavaWireField{{WriteMethod: "repeated", Elements: []parser.JavaWireField{{WriteMethod: "char_sequence"}}}}})
	registry.Register("vendor.IBinder", &parser.ParcelableDecl{ParcName: "IBinder"})
	registry.Register("vendor.CharSequence", &parser.ParcelableDecl{ParcName: "CharSequence"})
	registry.Register("example.PlainCycleA", &parser.ParcelableDecl{ParcName: "PlainCycleA", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "PlainCycleB"}}}})
	registry.Register("example.PlainCycleB", &parser.ParcelableDecl{ParcName: "PlainCycleB", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "PlainCycleA"}}}})
	registry.Register("example.FlagGated", &parser.ParcelableDecl{ParcName: "FlagGated", JavaWireFormat: []parser.JavaWireField{{Name: "Tail", WriteMethod: "int32", Condition: "aconfig:android.security.prevent_intent_redirect"}}})
	registry.Register("example.FlagHolder", &parser.ParcelableDecl{ParcName: "FlagHolder", JavaWireFormat: []parser.JavaWireField{{WriteMethod: "int32"}, {WriteMethod: "typed_object", GoType: "example.FlagGated"}}})
	registry.Register("example.MaskGated", &parser.ParcelableDecl{ParcName: "MaskGated", JavaWireFormat: []parser.JavaWireField{{Name: "Value", WriteMethod: "int32", Condition: "Mask & 1"}}})
	registry.Register("other.Inner", &parser.ParcelableDecl{ParcName: "Inner"})
	registry.Register("example.Outer.Nested", &parser.ParcelableDecl{ParcName: "Nested", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "example.Outer.Sibling"}}}})
	registry.Register("example.Outer.Sibling", &parser.ParcelableDecl{ParcName: "Sibling", NativeParcelable: true})
	registry.Register("example.Sibling", &parser.ParcelableDecl{ParcName: "Sibling"})
	opts := GenOptions{Registry: registry, CurrentPkg: "example", CurrentDef: "example.IExample"}
	cases := []struct {
		name string
		typ  *parser.TypeSpecifier
		want bool
	}{
		{"scalar", &parser.TypeSpecifier{Name: "int"}, false},
		{"direct", &parser.TypeSpecifier{Name: "FutureNative"}, true},
		{"nested", &parser.TypeSpecifier{Name: "example.Inner"}, true},
		{"union", &parser.TypeSpecifier{Name: "Choice"}, true},
		{"cycle", &parser.TypeSpecifier{Name: "CycleA"}, true},
		{"cycle without native", &parser.TypeSpecifier{Name: "PlainCycleA"}, false},
		{"qualified shadow", &parser.TypeSpecifier{Name: "other.Inner"}, false},
		{"nested lexical shadow", &parser.TypeSpecifier{Name: "example.Outer.Nested"}, true},
		{"array", &parser.TypeSpecifier{Name: "example.Inner", IsArray: true}, true},
		{"list", &parser.TypeSpecifier{Name: "List", TypeArgs: []*parser.TypeSpecifier{{Name: "example.Inner"}}}, true},
		{"map", &parser.TypeSpecifier{Name: "Map", TypeArgs: []*parser.TypeSpecifier{{Name: "String"}, {Name: "example.Inner"}}}, true},
		{"java delegate", &parser.TypeSpecifier{Name: "Java"}, true},
		{"java typed object", &parser.TypeSpecifier{Name: "JavaTyped"}, true},
		{"empty java wire", &parser.TypeSpecifier{Name: "EmptyJava"}, true},
		{"direct java delegate", &parser.TypeSpecifier{Name: "JavaDelegate"}, true},
		{"java wire override", &parser.TypeSpecifier{Name: "JavaOverride"}, false},
		{"aconfig gated java wire", &parser.TypeSpecifier{Name: "FlagGated"}, true},
		{"transitive aconfig gate", &parser.TypeSpecifier{Name: "FlagHolder"}, true},
		{"bitmask gate", &parser.TypeSpecifier{Name: "MaskGated"}, false},
		{"plain interface", &parser.TypeSpecifier{Name: "IPlain"}, true},
		{"repeated text", &parser.TypeSpecifier{Name: "RepeatedText"}, true},
		{"vendor binder", &parser.TypeSpecifier{Name: "vendor.IBinder"}, false},
		{"vendor text", &parser.TypeSpecifier{Name: "vendor.CharSequence"}, false},
		{"interface", &parser.TypeSpecifier{Name: "ISeparate"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &parser.MethodDecl{ReturnType: tc.typ}
			if got := methodNeedsNativeContext(m, opts); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	param := &parser.MethodDecl{Params: []*parser.ParamDecl{{Type: &parser.TypeSpecifier{Name: "FutureNative"}, Direction: parser.DirectionOut}}}
	if !methodNeedsNativeContext(param, opts) {
		t.Fatal("out parameters must propagate native context")
	}
}

// TestBuiltinContextWithoutRegistry checks target-sensitive builtins in isolation.
//
// Example: an out-only Binder parameter still needs the destination profile.
func TestBuiltinContextWithoutRegistry(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"IBinder", "CharSequence"} {
		method := &parser.MethodDecl{Params: []*parser.ParamDecl{{Type: &parser.TypeSpecifier{Name: name}, Direction: parser.DirectionOut}}}
		if !methodNeedsNativeContext(method, GenOptions{}) {
			t.Fatalf("%s out parameter must require context", name)
		}
	}
}

// TestNativeContextBoundNestedType follows the bound nested definition.
//
// Example: a nested parcelable's bound native field requires context.
func TestNativeContextBoundNestedType(t *testing.T) {
	t.Parallel()
	registry := resolver.NewTypeRegistry()
	registry.RegisterInPackage("Vendor.Pkg.outer.native", "Vendor.Pkg", &parser.ParcelableDecl{ParcName: "native", NativeParcelable: true})
	registry.RegisterInPackage("Vendor.Pkg.outer.inner", "Vendor.Pkg", &parser.ParcelableDecl{ParcName: "inner", Fields: []*parser.FieldDecl{{Type: &parser.TypeSpecifier{Name: "native", Binding: &parser.TypeBinding{Canonical: "Vendor.Pkg.outer.native", Package: "Vendor.Pkg", Type: "outer.native"}}}}})
	ref := &parser.TypeSpecifier{Name: "inner", Binding: &parser.TypeBinding{Canonical: "Vendor.Pkg.outer.inner", Package: "Vendor.Pkg", Type: "outer.inner"}}
	if !methodNeedsNativeContext(&parser.MethodDecl{ReturnType: ref}, GenOptions{Registry: registry}) {
		t.Fatal("bound nested native field must require context")
	}
}
