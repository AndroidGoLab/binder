package main

import (
	"go/ast"
	goparser "go/parser"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestReturnedInterfaceIdentityControlsCommands checks that a returned
// interface is not treated as a top-level service, without hiding its namesake.
//
// Example: returning two.IChild must not suppress other.IChild.
func TestReturnedInterfaceIdentityControlsCommands(t *testing.T) {
	if os.Getenv("BINDER_CLI_IDENTITY_CHILD") == "1" {
		require.NoError(t, run("specs", "output"))
		return
	}
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/AndroidGoLab/binder\n\ngo 1.23\n"), 0o644))

	for _, pkg := range []string{"two", "other"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, pkg), 0o755))
		source := "package " + pkg + `
import "context"
type IChild interface{}
type ChildProxy struct{}
func NewChildProxy() *ChildProxy { return nil }
func (p *ChildProxy) Ping(
	ctx context.Context,
) error { return nil }
`
		require.NoError(t, os.WriteFile(filepath.Join(root, pkg, "child.go"), []byte(source), 0o644))
		ps := &spec.PackageSpec{
			AIDLPackage: pkg,
			GoPackage: pkg,
			Interfaces: []spec.InterfaceSpec{{
				Name: "IChild",
				Descriptor: pkg + ".IChild",
				Methods: []spec.MethodSpec{{Name: "ping", ReturnType: spec.TypeRef{Name: "void"}}},
			}},
		}
		require.NoError(t, spec.WritePackageSpec(filepath.Join(root, "specs", pkg, "spec.yaml"), ps))
	}
	parent := &spec.PackageSpec{
		AIDLPackage: "parent",
		GoPackage: "parent",
		Interfaces: []spec.InterfaceSpec{{
			Name: "IParent",
			Descriptor: "parent.IParent",
			Methods: []spec.MethodSpec{{
				Name: "child",
				ReturnType: spec.TypeRef{Name: "IChild", Binding: &parser.TypeBinding{Canonical: "two.IChild", Package: "two", Type: "IChild"}},
			}},
		}},
	}
	require.NoError(t, spec.WritePackageSpec(filepath.Join(root, "specs", "parent", "spec.yaml"), parent))
	executable, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(executable, "-test.run=^TestReturnedInterfaceIdentityControlsCommands$")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "BINDER_CLI_IDENTITY_CHILD=1")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)

	_, err = os.Stat(filepath.Join(root, "output", "gen", "two", "commands.go"))
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(filepath.Join(root, "output", "gen", "other", "commands.go"))
	require.NoError(t, err)
}

// TestCLICompositeReferenceIdentity keeps distinct identities for equal spellings.
//
// Example: Map<first.Item, second.Item> keeps its key and value separate.
func TestCLICompositeReferenceIdentity(t *testing.T) {
	t.Parallel()
	first := spec.TypeRef{Name: "Item", Binding: &parser.TypeBinding{Canonical: "first.Item", Package: "first", Type: "Item"}}
	second := spec.TypeRef{Name: "Item", Binding: &parser.TypeBinding{Canonical: "second.Item", Package: "second", Type: "Item"}}
	ref := spec.TypeRef{
		Name: "Map",
		Binding: &parser.TypeBinding{Canonical: "Map"},
		TypeArgs: []spec.TypeRef{first, second},
	}
	key := resolveTypeKey("Item", modulePath+"/client", &ref.TypeArgs[0])
	value := resolveTypeKey("Item", modulePath+"/client", &ref.TypeArgs[1])
	require.Equal(t, modulePath+"/first:Item", key)
	require.Equal(t, modulePath+"/second:Item", value)
	require.NotEqual(t, key, value)
	gc := &genContext{
		iface: &interfaceInfo{ImportPath: modulePath + "/client"},
		importAliases: map[string]string{},
		aliasCounts: map[string]int{},
	}
	expr, err := goparser.ParseExpr(gc.resolveGoType("map[Item]Item", &ref))
	require.NoError(t, err)
	mapping, ok := expr.(*ast.MapType)
	require.True(t, ok)
	keySelector, ok := mapping.Key.(*ast.SelectorExpr)
	require.True(t, ok)
	valueSelector, ok := mapping.Value.(*ast.SelectorExpr)
	require.True(t, ok)
	require.Equal(t, "Item", keySelector.Sel.Name)
	require.Equal(t, "Item", valueSelector.Sel.Name)
	require.Equal(t, gc.importAliases[modulePath+"/first"], keySelector.X.(*ast.Ident).Name)
	require.Equal(t, gc.importAliases[modulePath+"/second"], valueSelector.X.(*ast.Ident).Name)
	require.NotEqual(t, keySelector.X.(*ast.Ident).Name, valueSelector.X.(*ast.Ident).Name)

	field := spec.FieldSpec{
		Name: "nested",
		Type: spec.TypeRef{Name: "Inner", Binding: &parser.TypeBinding{
			Canonical: "second.Outer.Inner", Package: "second", Type: "Outer.Inner",
		}},
	}
	require.Equal(t, modulePath+"/second:OuterInner", resolveTypeKey("Inner", modulePath+"/client", &field.Type))
	fieldExpr, err := goparser.ParseExpr(gc.resolveFieldGoType("Inner", &structInfo{ImportPath: modulePath + "/client"}, &field.Type))
	require.NoError(t, err)
	fieldSelector, ok := fieldExpr.(*ast.SelectorExpr)
	require.True(t, ok)
	require.Equal(t, "OuterInner", fieldSelector.Sel.Name)
	require.Equal(t, gc.importAliases[modulePath+"/second"], fieldSelector.X.(*ast.Ident).Name)
}

// TestCLILegacyAmbiguityIsDiagnosed rejects a legacy name with multiple targets.
//
// Example: an unbound Item cannot choose between first.Item and second.Item.
func TestCLILegacyAmbiguityIsDiagnosed(t *testing.T) {
	t.Parallel()
	packages := map[string]*spec.PackageSpec{
		"first": {AIDLPackage: "first", Parcelables: []spec.ParcelableSpec{{Name: "Item"}}},
		"second": {AIDLPackage: "second", Parcelables: []spec.ParcelableSpec{{Name: "Item"}}},
		"client": {
			AIDLPackage: "client",
			Interfaces: []spec.InterfaceSpec{{Name: "IClient", Methods: []spec.MethodSpec{{
				Name: "send", Params: []spec.ParamSpec{{Name: "value", Type: spec.TypeRef{Name: "Item"}}},
			}}}},
		},
	}
	err := normalizeCLITypeBindings(packages)
	require.Error(t, err)
	require.ErrorContains(t, err, "first.Item")
	require.ErrorContains(t, err, "second.Item")
	require.Less(t, strings.Index(err.Error(), "first.Item"), strings.Index(err.Error(), "second.Item"))
	require.ErrorContains(t, err, "regenerate")
}

// TestCLIMissingBindingIsNotRebound prevents a rival from replacing unknown identity.
//
// Example: unavailable missing.Item must not resolve to first.Item.
func TestCLIMissingBindingIsNotRebound(t *testing.T) {
	t.Parallel()
	for _, binding := range []*parser.TypeBinding{
		{Canonical: "missing.Item", Package: "missing", Type: "Item"},
		{Unresolved: true},
	} {
		packages := map[string]*spec.PackageSpec{
			"first": {AIDLPackage: "first", Parcelables: []spec.ParcelableSpec{{Name: "Item"}}},
			"client": {
				AIDLPackage: "client",
				Interfaces: []spec.InterfaceSpec{{Name: "IClient", Methods: []spec.MethodSpec{{
					Name: "send", Params: []spec.ParamSpec{{Name: "value", Type: spec.TypeRef{Name: "Item", Binding: binding}}},
				}}}},
			},
		}
		err := normalizeCLITypeBindings(packages)
		require.Error(t, err)
		require.ErrorContains(t, err, "Item")
		require.NotEqual(t, "first.Item", packages["client"].Interfaces[0].Methods[0].Params[0].Type.Binding.Canonical)
	}
}
