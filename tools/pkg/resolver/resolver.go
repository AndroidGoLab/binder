package resolver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
)

// Resolver resolves AIDL imports and builds a TypeRegistry.
//
// Resolver is NOT safe for concurrent use. While the underlying TypeRegistry
// is mutex-protected, the Resolver's own resolved map has no synchronization.
// Callers must ensure that only one goroutine calls Resolver methods at a time.
type Resolver struct {
	SearchPaths    []string
	Registry       *TypeRegistry
	Resolved       map[string]bool
	SkipUnresolved bool
	// DefinitionDocuments retains each definition's file-scoped imports.
	DefinitionDocuments map[string]*parser.Document
}

// New creates a Resolver that searches the given paths for AIDL files.
func New(
	searchPaths []string,
) *Resolver {
	return &Resolver{
		SearchPaths:         searchPaths,
		Registry:            NewTypeRegistry(),
		Resolved:            make(map[string]bool),
		DefinitionDocuments: make(map[string]*parser.Document),
	}
}

// SetSkipUnresolved configures whether the resolver silently skips
// imports that cannot be found in any search path. When true, missing
// imports are ignored instead of causing an error.
func (r *Resolver) SetSkipUnresolved(
	skip bool,
) {
	r.SkipUnresolved = skip
}

// ResolveFile parses an AIDL file and transitively resolves all its imports.
func (r *Resolver) ResolveFile(
	filename string,
) (_err error) {
	absPath, err := filepath.Abs(filename)
	if err != nil {
		return fmt.Errorf("resolver: abs path: %w", err)
	}

	if r.Resolved[absPath] {
		return nil
	}
	r.Resolved[absPath] = true

	doc, err := parser.ParseFile(filename)
	if err != nil {
		return fmt.Errorf("resolver: parsing %s: %w", filename, err)
	}

	return r.resolveDocument(doc, filename)
}

// ResolveDocument registers definitions from an already-parsed document
// and transitively resolves all its imports.
func (r *Resolver) ResolveDocument(
	doc *parser.Document,
	filename string,
) (_err error) {
	absPath, err := filepath.Abs(filename)
	if err != nil {
		return fmt.Errorf("resolver: abs path: %w", err)
	}

	if r.Resolved[absPath] {
		return nil
	}
	r.Resolved[absPath] = true

	return r.resolveDocument(doc, filename)
}

// RegisterDocument registers a document and resolves its imports without
// deduplicating it by filename.
//
// Example: an in-memory document can be generated without a source file.
func (r *Resolver) RegisterDocument(doc *parser.Document) error {
	if doc == nil {
		return fmt.Errorf("resolver: nil document")
	}
	filename := "<memory>"
	if doc.Package != nil && doc.Package.Pos.Filename != "" {
		filename = doc.Package.Pos.Filename
	}
	return r.resolveDocument(doc, filename)
}

func (r *Resolver) resolveDocument(
	doc *parser.Document,
	filename string,
) error {
	if r.DefinitionDocuments == nil {
		r.DefinitionDocuments = make(map[string]*parser.Document)
	}

	pkg := ""
	if doc.Package != nil {
		pkg = doc.Package.Name
	}

	for _, def := range doc.Definitions {
		qualifiedName := def.GetName()
		if pkg != "" {
			qualifiedName = pkg + "." + def.GetName()
		}
		r.DefinitionDocuments[qualifiedName] = doc
		r.Registry.RegisterInPackage(qualifiedName, pkg, def)
		r.registerNestedTypes(qualifiedName, def, doc)
	}

	for _, imp := range doc.Imports {
		if err := r.resolveImport(imp.Name); err != nil {
			return fmt.Errorf("resolver: resolving import %q from %s: %w", imp.Name, filename, err)
		}
	}

	return nil
}

// registerNestedTypes recursively registers nested type definitions
// with dot-separated qualified names (e.g. "pkg.Outer.Inner").
func (r *Resolver) registerNestedTypes(
	parentName string,
	def parser.Definition,
	doc *parser.Document,
) {
	var nested []parser.Definition
	switch d := def.(type) {
	case *parser.ParcelableDecl:
		nested = d.NestedTypes
	case *parser.InterfaceDecl:
		nested = d.NestedTypes
	case *parser.UnionDecl:
		nested = d.NestedTypes
	}

	for _, nd := range nested {
		qualifiedName := parentName + "." + nd.GetName()
		r.DefinitionDocuments[qualifiedName] = doc
		pkg := ""
		if doc.Package != nil {
			pkg = doc.Package.Name
		}
		r.Registry.RegisterInPackage(qualifiedName, pkg, nd)
		r.registerNestedTypes(qualifiedName, nd, doc)
	}
}

// resolveImport finds and resolves an AIDL file by its qualified name.
func (r *Resolver) resolveImport(
	qualifiedName string,
) error {
	if _, ok := r.Registry.Lookup(qualifiedName); ok {
		return nil
	}
	if isIgnorableImport(qualifiedName) {
		return nil
	}

	// Nested declarations live in their outer declaration's AIDL file.
	// Search the longest possible type path first, then its enclosing paths.
	for candidate := qualifiedName; candidate != ""; {
		relPath := strings.ReplaceAll(candidate, ".", "/") + ".aidl"
		for _, searchPath := range r.SearchPaths {
			fullPath := filepath.Join(searchPath, relPath)
			_, err := os.Stat(fullPath)
			switch {
			case err == nil:
				if err := r.ResolveFile(fullPath); err != nil {
					return err
				}
				if _, ok := r.Registry.Lookup(qualifiedName); ok || r.SkipUnresolved {
					return nil
				}
				return fmt.Errorf("AIDL file %s does not declare imported type %q", fullPath, qualifiedName)
			case errors.Is(err, os.ErrNotExist):
				continue
			default:
				return fmt.Errorf("checking AIDL import %q at %s: %w", qualifiedName, fullPath, err)
			}
		}
		dot := strings.LastIndexByte(candidate, '.')
		if dot < 0 {
			break
		}
		candidate = candidate[:dot]
	}

	if r.SkipUnresolved {
		return nil
	}
	return fmt.Errorf("cannot find AIDL file for %q in search paths", qualifiedName)
}

// isIgnorableImport identifies AIDL's builtins and exact Java-style imports.
//
// Example: importing android.os.IBinder does not require an AIDL source file.
func isIgnorableImport(name string) bool {
	if parser.BuiltinTypeIdentity(name) != "" {
		return true
	}
	switch name {
	case "android.os.IInterface", "android.os.IBinder", "android.os.Parcelable", "android.os.Parcel",
		"android.content.Context", "java.lang.String", "java.lang.CharSequence":
		return true
	default:
		return false
	}
}
