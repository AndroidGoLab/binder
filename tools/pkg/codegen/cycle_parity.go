package codegen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	goparser "go/parser"
	"go/token"
	"path"
	"strconv"
)

// cycleParityShape compares the ordered declaration bodies by resolved import identity.
//
// Example: netTypes.Uri and types.Uri normalize alike when their imports match.
func cycleParityShape(
	src []byte,
	splitOwners map[string]string,
) (string, error) {
	files := token.NewFileSet()
	file, err := goparser.ParseFile(files, "", src, 0)
	if err != nil {
		return "", fmt.Errorf("parsing parity source: %w", err)
	}
	aliases := make(map[string]string, len(file.Imports))
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return "", fmt.Errorf("decoding parity import %s: %w", spec.Path.Value, err)
		}
		alias := path.Base(importPath)
		if spec.Name != nil {
			alias = spec.Name.Name
		}
		aliases[alias] = importPath
	}
	var result bytes.Buffer
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
		case *ast.FuncDecl:
			// Only the canonical emission registers the Java class, so each
			// class has one Go type; that init is neither declaration nor codec.
			if isClassRegistrationInit(d) {
				continue
			}
		}
		ast.Inspect(decl,
			// Normalize only unresolved package qualifiers, not local names.
			//
			// Example: a local named after an import remains untouched.
			func(node ast.Node) bool {
				selector, ok := node.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				ident, ok := selector.X.(*ast.Ident)
				if ok && ident.Obj == nil && aliases[ident.Name] != "" {
					importPath := aliases[ident.Name]
					if owner := splitOwners[importPath+"."+selector.Sel.Name]; owner != "" {
						importPath = owner
					}
					ident.Name = importPath
				}
				return true
			})
		if err := format.Node(&result, files, decl); err != nil {
			return "", fmt.Errorf("formatting parity declaration: %w", err)
		}
		result.WriteByte('\n')
	}
	return result.String(), nil
}

// isClassRegistrationInit reports whether decl is an init whose whole body
// is one parcel.RegisterParcelableClass call.
//
// Example: func init() { parcel.RegisterParcelableClass[Value]("a.Value") }.
func isClassRegistrationInit(decl *ast.FuncDecl) bool {
	if decl.Recv != nil || decl.Name.Name != "init" || decl.Body == nil || len(decl.Body.List) != 1 {
		return false
	}
	stmt, ok := decl.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := stmt.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	fun := call.Fun
	if index, ok := fun.(*ast.IndexExpr); ok {
		fun = index.X
	}
	selector, ok := fun.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "RegisterParcelableClass"
}

// verifyCycleParity rejects every unexplained declaration or codec difference.
//
// Example: moving a guard past a wire slot fails generation.
func verifyCycleParity(
	canonical, copy []byte,
	splitOwners ...map[string]string,
) error {
	var owners map[string]string
	if len(splitOwners) != 0 {
		owners = splitOwners[0]
	}
	a, err := cycleParityShape(canonical, owners)
	if err != nil {
		return fmt.Errorf("canonical: %w", err)
	}
	b, err := cycleParityShape(copy, owners)
	if err != nil {
		return fmt.Errorf("cycle copy: %w", err)
	}
	if a != b {
		return fmt.Errorf("split declaration or codec differs from canonical emission")
	}
	return nil
}
