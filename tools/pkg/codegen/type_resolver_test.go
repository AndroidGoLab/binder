package codegen

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
)

// TestBoundTypeIdentity distinguishes references sharing the same spelling.
//
// Example: two imported Item types resolve to their respective packages.
func TestBoundTypeIdentity(t *testing.T) {
	t.Parallel()
	reg := resolver.NewTypeRegistry()
	reg.Register("first.Item", &parser.ParcelableDecl{ParcName: "Item"})
	reg.Register("second.Item", &parser.InterfaceDecl{IntfName: "Item"})
	r := NewTypeRefResolver(reg, "client", NewGoFile("client"))
	first := &parser.TypeSpecifier{Name: "Item", Binding: &parser.TypeBinding{Canonical: "first.Item", Package: "first", Type: "Item"}}
	second := &parser.TypeSpecifier{Name: "Item", Binding: &parser.TypeBinding{Canonical: "second.Item", Package: "second", Type: "Item"}}
	assert.Equal(t, "first.Item", r.GoTypeRef(first))
	assert.Equal(t, "second.Item", r.GoTypeRef(second))
	assert.False(t, MarshalForTypeWithRegistry(first, reg, "client").IsInterface)
	assert.True(t, MarshalForTypeWithRegistry(second, reg, "client").IsInterface)
}

// TestMissingBoundTypeNeverResolvesRival preserves an unavailable identity.
//
// Example: missing.Item must not select loaded rival.missing.Item.
func TestMissingBoundTypeNeverResolvesRival(t *testing.T) {
	t.Parallel()
	reg := resolver.NewTypeRegistry()
	reg.Register("rival.missing.Item", &parser.InterfaceDecl{IntfName: "Item"})
	ref := &parser.TypeSpecifier{Name: "Item", Binding: &parser.TypeBinding{Canonical: "missing.Item", Package: "missing", Type: "Item"}}
	r := NewTypeRefResolver(reg, "client", NewGoFile("client"))
	assert.Empty(t, r.GoTypeRef(ref))
	assert.Empty(t, marshalForTypeWithCycleCheck(ref, GenOptions{Registry: reg}, r))
}

// TestCycleExpansionRejectsAmbiguousNames prevents cycle placement of a rival.
//
// Example: missing.Item never matches other.missing.Item.
func TestCycleExpansionRejectsAmbiguousNames(t *testing.T) {
	t.Parallel()
	reg := resolver.NewTypeRegistry()
	reg.Register("local.Item", &parser.ParcelableDecl{ParcName: "Item"})
	reg.Register("other.Item", &parser.ParcelableDecl{ParcName: "Item"})
	reg.Register("other.missing.Item", &parser.ParcelableDecl{ParcName: "Item"})
	assert.Empty(t, resolveTypeQN("Item", "local", reg))
	assert.Empty(t, resolveTypeQN("missing.Item", "local", reg))
	assert.Equal(t, "local.Item", resolveTypeQN("local.Item", "local", reg))
}

// TestNormalizeParcelableHolder allows only a scalar builtin holder field.
//
// Example: a vendor-defined ParcelableHolder remains an ordinary user type.
func TestNormalizeParcelableHolder(t *testing.T) {
	t.Parallel()
	reg := resolver.NewTypeRegistry()
	reg.RegisterInPackage("vendor.ParcelableHolder", "vendor", &parser.ParcelableDecl{ParcName: "ParcelableHolder"})
	field := &parser.TypeSpecifier{Name: "ParcelableHolder", Binding: &parser.TypeBinding{Canonical: "ParcelableHolder"}}
	reg.RegisterInPackage("client.Container", "client", &parser.ParcelableDecl{ParcName: "Container", Fields: []*parser.FieldDecl{{FieldName: "holder", Type: field}}})
	assert.NoError(t, NormalizeTypeBindings(reg))
	field.IsArray = true
	assert.ErrorContains(t, NormalizeTypeBindings(reg), "requires a scalar parcelable field")
	field.IsArray = false
	field.Binding = &parser.TypeBinding{Canonical: "vendor.ParcelableHolder", Package: "vendor", Type: "ParcelableHolder"}
	assert.NoError(t, NormalizeTypeBindings(reg))
}

// TestNormalizeTypeBindingsRejectsAmbiguity verifies legacy references do not
// inherit a lost import from package proximity.
//
// Example: an Item present in two packages requires explicit identity.
func TestNormalizeTypeBindingsRejectsAmbiguity(t *testing.T) {
	t.Parallel()
	reg := resolver.NewTypeRegistry()
	reg.Register("client.Item", &parser.ParcelableDecl{ParcName: "Item"})
	reg.Register("other.Item", &parser.ParcelableDecl{ParcName: "Item"})
	field := &parser.TypeSpecifier{Name: "Item"}
	reg.Register("client.Container", &parser.ParcelableDecl{ParcName: "Container", Fields: []*parser.FieldDecl{{FieldName: "item", Type: field}}})
	err := NormalizeTypeBindings(reg)
	assert.ErrorContains(t, err, "client.Item")
	assert.ErrorContains(t, err, "other.Item")
	assert.Nil(t, field.Binding)
}

// TestBoundBuiltinClassification distinguishes builtin aliases from user types.
//
// Example: a vendor IBinder is not the AIDL IBinder primitive.
func TestBoundBuiltinClassification(t *testing.T) {
	t.Parallel()
	reg := resolver.NewTypeRegistry()
	reg.Register("vendor.IBinder", &parser.ParcelableDecl{ParcName: "IBinder"})
	builtin := &parser.TypeSpecifier{Name: "IBinder", Binding: &parser.TypeBinding{Canonical: "IBinder"}}
	user := &parser.TypeSpecifier{Name: "IBinder", Binding: &parser.TypeBinding{Canonical: "vendor.IBinder", Package: "vendor", Type: "IBinder"}}
	assert.True(t, fieldRequiresBinderImport(builtin, GenOptions{Registry: reg}, nil))
	assert.False(t, fieldRequiresBinderImport(user, GenOptions{Registry: reg}, nil))
}

// TestNormalizeTypeBindingsRequiresWireBoundary prevents signature adaptation
// from silently omitting a parameter whose binary name is unknown.
//
// Example: a nested user type needs its exact package/type boundary.
func TestNormalizeTypeBindingsRequiresWireBoundary(t *testing.T) {
	t.Parallel()
	reg := resolver.NewTypeRegistry()
	reg.Register("vendor.Outer.Item", &parser.ParcelableDecl{ParcName: "Item"})
	param := &parser.TypeSpecifier{Name: "Item", Binding: &parser.TypeBinding{Canonical: "vendor.Outer.Item"}}
	reg.Register("client.Service", &parser.InterfaceDecl{IntfName: "Service", Methods: []*parser.MethodDecl{{
		MethodName: "send",
		ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params:     []*parser.ParamDecl{{Type: param, Direction: parser.DirectionIn}},
	}}})
	assert.ErrorContains(t, NormalizeTypeBindings(reg), "package/type boundary")
	param.Binding.Package = "vendor"
	param.Binding.Type = "Outer.Item"
	assert.NoError(t, NormalizeTypeBindings(reg))
}

func TestIsForwardDeclared_CppHeader(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.NativeHandle", &parser.ParcelableDecl{
		ParcName:  "NativeHandle",
		CppHeader: "cutils/native_handle.h",
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.True(t, r.isForwardDeclared("android.os.NativeHandle"))
}

func TestIsForwardDeclared_NdkHeader(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.SomeNdk", &parser.ParcelableDecl{
		ParcName:  "SomeNdk",
		NdkHeader: "some/ndk_header.h",
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.True(t, r.isForwardDeclared("android.os.SomeNdk"))
}

func TestIsForwardDeclared_RustType(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.SomeRust", &parser.ParcelableDecl{
		ParcName: "SomeRust",
		RustType: "some::RustType",
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.True(t, r.isForwardDeclared("android.os.SomeRust"))
}

func TestIsForwardDeclared_JavaOnlyEmpty(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.content.Intent", &parser.ParcelableDecl{
		ParcName: "Intent",
	})

	r := NewTypeRefResolver(reg, "android.content", NewGoFile("content"))
	assert.False(t, r.isForwardDeclared("android.content.Intent"))
}

func TestIsForwardDeclared_WithConstants(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.Config", &parser.ParcelableDecl{
		ParcName: "Config",
		Constants: []*parser.ConstantDecl{
			{
				ConstName: "VERSION",
				Type:      &parser.TypeSpecifier{Name: "int"},
				Value:     &parser.IntegerLiteral{Value: "1"},
			},
		},
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.False(t, r.isForwardDeclared("android.os.Config"))
}

func TestIsForwardDeclared_WithFields(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.Info", &parser.ParcelableDecl{
		ParcName: "Info",
		Fields: []*parser.FieldDecl{
			{
				FieldName: "name",
				Type:      &parser.TypeSpecifier{Name: "String"},
			},
		},
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.False(t, r.isForwardDeclared("android.os.Info"))
}

func TestIsForwardDeclared_WithNestedTypes(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.Container", &parser.ParcelableDecl{
		ParcName: "Container",
		NestedTypes: []parser.Definition{
			&parser.EnumDecl{EnumName: "Status"},
		},
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.False(t, r.isForwardDeclared("android.os.Container"))
}

func TestIsForwardDeclared_NonParcelable(t *testing.T) {
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.IService", &parser.InterfaceDecl{
		IntfName: "IService",
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.False(t, r.isForwardDeclared("android.os.IService"))
}

func TestIsForwardDeclared_NotFound(t *testing.T) {
	reg := resolver.NewTypeRegistry()

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.False(t, r.isForwardDeclared("android.os.Unknown"))
}

func TestIsForwardDeclared_NilRegistry(t *testing.T) {
	r := NewTypeRefResolver(nil, "android.os", NewGoFile("os"))
	assert.False(t, r.isForwardDeclared("android.os.Anything"))
}

func TestReserveNames_AvoidsParamNameClash(t *testing.T) {
	// When a parameter named "provider" exists and the import path ends
	// in "provider", the alias must be disambiguated to avoid shadowing.
	reg := resolver.NewTypeRegistry()
	reg.Register("android.location.provider.ProviderProperties", &parser.ParcelableDecl{
		ParcName: "ProviderProperties",
	})

	f := NewGoFile("location")
	r := NewTypeRefResolver(reg, "android.location", f)

	// Reserve "provider" as if a method has a parameter named "provider".
	r.ReserveNames([]string{"provider"})

	goType := r.GoTypeRef(&parser.TypeSpecifier{Name: "android.location.provider.ProviderProperties"})

	// The alias must NOT be "provider" because that's a reserved param name.
	assert.NotEqual(t, "provider.ProviderProperties", goType,
		"import alias must not clash with reserved parameter name")
	assert.Contains(t, goType, "ProviderProperties",
		"type name must still reference ProviderProperties")

	// Verify the alias used in the import is not "provider".
	for _, alias := range f.Imports {
		assert.NotEqual(t, "provider", alias,
			"import alias must not match reserved parameter name")
	}
}

func TestReserveNames_NoClashWhenParamDiffers(t *testing.T) {
	// When no parameter name matches the import alias, it stays short.
	reg := resolver.NewTypeRegistry()
	reg.Register("android.location.provider.ProviderProperties", &parser.ParcelableDecl{
		ParcName: "ProviderProperties",
	})

	f := NewGoFile("location")
	r := NewTypeRefResolver(reg, "android.location", f)

	// Reserve a name that does NOT match "provider".
	r.ReserveNames([]string{"name", "enabled"})

	goType := r.GoTypeRef(&parser.TypeSpecifier{Name: "android.location.provider.ProviderProperties"})

	// The alias should remain "provider" since no conflict exists.
	assert.Equal(t, "provider.ProviderProperties", goType)
}

func TestIsForwardDeclared_CppHeaderWithConstants(t *testing.T) {
	// A parcelable with CppHeader but also constants should NOT be
	// considered forward-declared (it has real content).
	reg := resolver.NewTypeRegistry()
	reg.Register("android.os.Hybrid", &parser.ParcelableDecl{
		ParcName:  "Hybrid",
		CppHeader: "some/header.h",
		Constants: []*parser.ConstantDecl{
			{
				ConstName: "FLAG",
				Type:      &parser.TypeSpecifier{Name: "int"},
				Value:     &parser.IntegerLiteral{Value: "0"},
			},
		},
	})

	r := NewTypeRefResolver(reg, "android.os", NewGoFile("os"))
	assert.False(t, r.isForwardDeclared("android.os.Hybrid"))
}
