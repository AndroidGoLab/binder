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
	"strings"
)

// cycleParityShape compares the ordered declaration bodies by resolved import identity.
//
// Example: netTypes.Uri and types.Uri normalize alike when their imports match.
func cycleParityShape(src []byte) (string, error) {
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
		aliases[alias] = strings.TrimSuffix(importPath, "/types")
	}
	var result bytes.Buffer
	for _, decl := range file.Decls {
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.IMPORT {
			continue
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
					ident.Name = aliases[ident.Name]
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

// verifyCycleParity rejects every unexplained declaration or codec difference.
//
// Example: moving a guard past a wire slot fails generation.
func verifyCycleParity(canonical, copy []byte) error {
	a, err := cycleParityShape(canonical)
	if err != nil {
		return fmt.Errorf("canonical: %w", err)
	}
	b, err := cycleParityShape(copy)
	if err != nil {
		return fmt.Errorf("cycle copy: %w", err)
	}
	if a != b {
		return fmt.Errorf("split declaration or codec differs from canonical emission")
	}
	return nil
}
