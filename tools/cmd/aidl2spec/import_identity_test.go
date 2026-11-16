package main

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestImportedTypeIdentity checks that per-file imports survive spec generation
// and select the right public Go parameter type even when names collide.
//
// Example: two interfaces in the same AIDL package import different Item types.
func TestImportedTypeIdentity(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	files := map[string]string{
		"first/Item.aidl": "package first; parcelable Item { int value; }",
		"second/Item.aidl": "package second; parcelable Item { int value; }",
		"client/IFirst.aidl": "package client; import first.Item; interface IFirst { void send(in Item value); }",
		"client/ISecond.aidl": "package client; import second.Item; interface ISecond { void send(in Item value); }",
		"client/IBuiltin.aidl": "package client; import android.os.IBinder; interface IBuiltin { void send(in IBinder value); }",
		"client/IShadow.aidl": "package client; import first.Item; interface IShadow { parcelable Item { int value; } void send(in Item value); }",
		"client/IUnresolved.aidl": "package client; import missing.Data; interface IUnresolved { void send(in Data value); }",
		"client/IList.aidl": "package client; import first.Item; interface IList { void send(in List<Item> value); }",
	}
	var inputs []string
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		inputs = append(inputs, path)
	}

	specDir := filepath.Join(root, "specs")
	require.NoError(t, runExplicitFiles(specDir, []string{root}, inputs, typeCorrectionInput{}))
	// Existing specs contain unqualified names and no import metadata.
	legacy := &spec.PackageSpec{
		AIDLPackage: "legacy",
		GoPackage:   "legacy",
		Parcelables: []spec.ParcelableSpec{{
			Name: "LegacyData",
			Fields: []spec.FieldSpec{{Name: "value", Type: spec.TypeRef{Name: "int"}}},
		}},
		Interfaces: []spec.InterfaceSpec{{
			Name: "ILegacy",
			Descriptor: "legacy.ILegacy",
			Methods: []spec.MethodSpec{{
				Name: "send",
				ReturnType: spec.TypeRef{Name: "void"},
				Params: []spec.ParamSpec{{Name: "value", Type: spec.TypeRef{Name: "LegacyData"}, Direction: spec.DirectionIn}},
			}},
		}},
	}
	require.NoError(t, spec.WritePackageSpec(filepath.Join(specDir, "legacy", "spec.yaml"), legacy))
	// Supply this definition only after AIDL conversion to exercise a missing
	// source import whose identity must survive in the intermediate spec.
	missing := &spec.PackageSpec{
		AIDLPackage: "missing",
		GoPackage:   "missing",
		Parcelables: []spec.ParcelableSpec{{
			Name: "Data",
			Fields: []spec.FieldSpec{{Name: "value", Type: spec.TypeRef{Name: "int"}}},
		}},
	}
	require.NoError(t, spec.WritePackageSpec(filepath.Join(specDir, "missing", "spec.yaml"), missing))
	outputDir := filepath.Join(root, "generated")
	cmd := exec.Command("go", "run", "../spec2go", "-specs", specDir, "-output", outputDir)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)

	for _, tc := range []struct {
		dir, file, iface, importPath, typeName string
		list                                  bool
	}{
		{"client", "ifirst.go", "IFirst", "github.com/AndroidGoLab/binder/first", "Item", false},
		{"client", "isecond.go", "ISecond", "github.com/AndroidGoLab/binder/second", "Item", false},
		{"client", "ibuiltin.go", "IBuiltin", "github.com/AndroidGoLab/binder/binder", "IBinder", false},
		{"client", "ishadow.go", "IShadow", "", "IShadowItem", false},
		{"client", "iunresolved.go", "IUnresolved", "github.com/AndroidGoLab/binder/missing", "Data", false},
		{"client", "ilist.go", "IList", "github.com/AndroidGoLab/binder/first", "Item", true},
		{"legacy", "ilegacy.go", "ILegacy", "", "LegacyData", false},
	} {
		file, err := goparser.ParseFile(token.NewFileSet(), filepath.Join(outputDir, tc.dir, tc.file), nil, 0)
		require.NoError(t, err)
		imports := make(map[string]string)
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			require.NoError(t, err)
			alias := filepath.Base(path)
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			imports[alias] = path
		}
		var parameter ast.Expr
		for _, decl := range file.Decls {
			general, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, item := range general.Specs {
				typeSpec, ok := item.(*ast.TypeSpec)
				if !ok || typeSpec.Name.Name != tc.iface {
					continue
				}
				iface, ok := typeSpec.Type.(*ast.InterfaceType)
				require.True(t, ok)
				for _, method := range iface.Methods.List {
					if len(method.Names) == 0 || method.Names[0].Name != "Send" {
						continue
					}
					signature, ok := method.Type.(*ast.FuncType)
					require.True(t, ok)
					require.Len(t, signature.Params.List, 2)
					parameter = signature.Params.List[1].Type
				}
			}
		}
		require.NotNil(t, parameter, "%s.Send not found", tc.iface)
		if tc.list {
			list, ok := parameter.(*ast.ArrayType)
			require.True(t, ok, "%s.Send must use a list, got %T", tc.iface, parameter)
			parameter = list.Elt
		}
		if pointer, ok := parameter.(*ast.StarExpr); ok {
			parameter = pointer.X
		}
		if tc.importPath == "" {
			local, ok := parameter.(*ast.Ident)
			require.True(t, ok, "%s.Send must use its nested type, got %T", tc.iface, parameter)
			require.Equal(t, tc.typeName, local.Name)
			continue
		}
		selector, ok := parameter.(*ast.SelectorExpr)
		require.True(t, ok, "%s.Send must use an imported Item, got %T", tc.iface, parameter)
		alias, ok := selector.X.(*ast.Ident)
		require.True(t, ok)
		require.Equal(t, tc.typeName, selector.Sel.Name)
		require.Equal(t, tc.importPath, imports[alias.Name])
	}
}
