package resolver

import (
	"fmt"
	"sort"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
)

// BindTypes binds references after all documents and imports have been registered.
//
// Example: identical names in two documents retain their distinct imports.
func (r *Resolver) BindTypes() error {
	defs := r.Registry.All()
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	sort.Strings(names)
	documentImports := make(map[*parser.Document]map[string]string)
	for _, name := range names {
		doc := r.DefinitionDocuments[name]
		if doc == nil {
			continue
		}
		imports, seen := documentImports[doc]
		if !seen {
			imports = make(map[string]string, len(doc.Imports))
			for _, imp := range doc.Imports {
				short := imp.Name[strings.LastIndex(imp.Name, ".")+1:]
				if previous, ok := imports[short]; ok && previous != imp.Name {
					candidates := []string{previous, imp.Name}
					sort.Strings(candidates)
					return fmt.Errorf("%s: %s: conflicting imports for %s: %s and %s", imp.Pos, name, short, candidates[0], candidates[1])
				}
				imports[short] = imp.Name
			}
			documentImports[doc] = imports
		}
		b := documentBinder{resolver: r, doc: doc, scope: name, imports: imports}
		b.bindDefinition(defs[name])
	}
	return nil
}

// documentBinder binds references in one lexical definition.
//
// Example: a nested declaration shadows a file import.
type documentBinder struct {
	resolver *Resolver
	doc      *parser.Document
	scope    string
	imports  map[string]string
}

// bindDefinition visits the types belonging directly to a definition.
//
// Example: interface method parameters are bound in their interface scope.
func (b documentBinder) bindDefinition(def parser.Definition) {
	var fields []*parser.FieldDecl
	var constants []*parser.ConstantDecl
	switch d := def.(type) {
	case *parser.InterfaceDecl:
		constants = d.Constants
		for _, m := range d.Methods {
			b.bind(m.ReturnType)
			for _, p := range m.Params {
				b.bind(p.Type)
			}
		}
	case *parser.ParcelableDecl:
		fields, constants = d.Fields, d.Constants
	case *parser.UnionDecl:
		fields, constants = d.Fields, d.Constants
	case *parser.EnumDecl:
		b.bind(d.BackingType)
	}
	for _, field := range fields {
		b.bind(field.Type)
	}
	for _, constant := range constants {
		b.bind(constant.Type)
	}
}

// bind preserves the spelling while recording the best source-proven identity.
//
// Example: an unavailable explicit import still supplies its canonical name.
func (b documentBinder) bind(ts *parser.TypeSpecifier) {
	if ts == nil {
		return
	}
	for _, arg := range ts.TypeArgs {
		b.bind(arg)
	}
	if builtin := parser.BuiltinTypeIdentity(ts.Name); builtin != "" {
		ts.Binding = &parser.TypeBinding{Canonical: builtin}
		return
	}
	root, suffix, _ := strings.Cut(ts.Name, ".")
	pkg := ""
	if b.doc.Package != nil {
		pkg = b.doc.Package.Name
	}
	for scope := b.scope; scope != "" && scope != pkg; {
		candidate := scope + "." + root
		if _, ok := b.resolver.Registry.Lookup(candidate); ok {
			if suffix != "" {
				candidate += "." + suffix
				if _, ok := b.resolver.Registry.Lookup(candidate); !ok {
					ts.Binding = &parser.TypeBinding{Unresolved: true}
					return
				}
			}
			b.setBinding(ts, candidate)
			return
		}
		idx := strings.LastIndex(scope, ".")
		if idx < 0 {
			break
		}
		scope = scope[:idx]
	}
	relativeScope := strings.TrimPrefix(b.scope, pkg+".")
	if strings.Contains(relativeScope, ".") && (ts.Name == relativeScope || ts.Name == relativeScope[strings.LastIndex(relativeScope, ".")+1:]) {
		b.setBinding(ts, b.scope)
		return
	}
	if imported, ok := b.imports[root]; ok {
		if suffix != "" {
			imported += "." + suffix
		}
		b.setBinding(ts, imported)
		return
	}
	for _, imported := range b.imports {
		if ts.Name == imported {
			b.setBinding(ts, imported)
			return
		}
	}
	if _, ok := b.resolver.Registry.Lookup(ts.Name); ok {
		b.setBinding(ts, ts.Name)
		return
	}
	candidate := pkg + "." + ts.Name
	if _, ok := b.resolver.Registry.Lookup(candidate); ok {
		b.setBinding(ts, candidate)
		return
	}
	ts.Binding = &parser.TypeBinding{Unresolved: true}
}

// setBinding records the package/type boundary only when source proves it.
//
// Example: a loaded nested definition retains its owning package.
func (b documentBinder) setBinding(ts *parser.TypeSpecifier, canonical string) {
	binding := &parser.TypeBinding{Canonical: canonical}
	if doc := b.resolver.DefinitionDocuments[canonical]; doc != nil && doc.Package != nil {
		binding.Package = doc.Package.Name
		binding.Type = strings.TrimPrefix(canonical, binding.Package+".")
	}
	ts.Binding = binding
}
