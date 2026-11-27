package codegen

import (
	"errors"
	"fmt"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/AndroidGoLab/binder/tools/pkg/validate"
)

// Generator generates Go code from AIDL files.
type Generator struct {
	Resolver   *resolver.Resolver
	OutputDir  string
	SkipErrors bool
	// NativeImplsDir, when non-empty, is the path to a directory containing
	// hand-written Go files for native parcelables (those with
	// NativeParcelable=true in their spec). Files are copied to OutputDir
	// after code generation, preserving their relative directory structure.
	NativeImplsDir string
	// CycleTypes collects empty parcelables that were redirected to "types"
	// sub-packages during codegen to break import cycles. Populated during
	// GenerateAll and used to generate the sub-package files afterward.
	// Maps qualified AIDL name → types sub-package AIDL name.
	CycleTypes          map[string]string
	IncompleteCodecs    map[string]bool
	NativeScannerInputs NativeScannerInputs
}

// NewGenerator creates a Generator that writes output to outputDir.
func NewGenerator(
	r *resolver.Resolver,
	outputDir string,
) *Generator {
	return &Generator{
		Resolver:  r,
		OutputDir: outputDir,
	}
}

// SetSkipErrors configures whether the generator skips definitions
// that fail codegen and continues with the rest.
func (g *Generator) SetSkipErrors(
	skip bool,
) {
	g.SkipErrors = skip
}

// GenerateFile generates Go code for all definitions in a single AIDL document.
// It runs semantic validation before code generation.
func (g *Generator) GenerateFile(
	doc *parser.Document,
) (_err error) {
	if err := g.Resolver.RegisterDocument(doc); err != nil {
		return fmt.Errorf("registering AIDL document: %w", err)
	}
	if err := g.Resolver.BindTypes(); err != nil {
		return fmt.Errorf("binding AIDL types: %w", err)
	}
	if err := NormalizeTypeBindings(g.Resolver.Registry); err != nil {
		return fmt.Errorf("normalizing AIDL types: %w", err)
	}
	if errs := g.validateDocument(doc); len(errs) > 0 {
		if !g.SkipErrors {
			return errors.Join(errs...)
		}
	}

	pkg := ""
	if doc.Package != nil {
		pkg = doc.Package.Name
	}

	goPackage := lastPackageSegment(pkg)
	if goPackage == "" {
		goPackage = "aidl"
	}

	outDir := filepath.Join(g.OutputDir, AIDLToGoPackage(pkg))

	for _, def := range doc.Definitions {
		qualifiedName := def.GetName()
		if pkg != "" {
			qualifiedName = pkg + "." + def.GetName()
		}

		src, err := g.generateDefinition(def, goPackage, qualifiedName)
		if err != nil {
			return fmt.Errorf("generating %s: %w", qualifiedName, err)
		}

		if src == nil {
			continue
		}

		fileName := AIDLToGoFileName(def.GetName())
		if err := writeOutputFile(outDir, fileName, src); err != nil {
			return fmt.Errorf("writing %s: %w", fileName, err)
		}
	}

	return nil
}

// GenerateAll generates Go code for all definitions registered in the resolver.
// If skipErrors is false (default), generation stops at the first error.
// Use SetSkipErrors(true) to skip definitions that fail codegen and continue.
func (g *Generator) GenerateAll() (_err error) {
	registry := g.Resolver.Registry
	if err := g.Resolver.BindTypes(); err != nil {
		return fmt.Errorf("binding AIDL types: %w", err)
	}
	if err := NormalizeTypeBindings(registry); err != nil {
		return fmt.Errorf("normalizing AIDL types: %w", err)
	}
	allDefs := registry.All()

	// Build the import graph for cycle detection. SCC and back-edge
	// computation uses AIDL field edges only (for stability).
	// JavaWireFormat typed_object edges are added after SCC computation
	// so they're visible to WouldCreateCycle (BFS) without destabilizing
	// the back-edge selection for unrelated packages.
	importGraph := BuildImportGraph(registry)
	importGraph.AddJavaWireFormatEdges(registry)

	// Detect Go type name collisions within the same package. When a
	// nested type like "VolumeShaper.Configuration" flattens to
	// "VolumeShaperConfiguration" and a real type with that name also
	// exists, skip the empty forward-declared one.
	skippedDefs := g.detectGoNameCollisions(allDefs)
	windowOwner, hasWindowLeaf := allDefs[windowConfigurationIdentity].(*parser.ParcelableDecl)
	hasWindowLeaf = hasWindowLeaf && !skippedDefs[windowConfigurationIdentity] && len(windowOwner.JavaWireFormat) != 0
	windowPlan := windowConfigurationOwnership{emitLeaf: hasWindowLeaf, skipped: skippedDefs[windowConfigurationIdentity]}.apply

	// Collect the set of output file paths and directories that will
	// be generated. Used later to remove stale files from previous
	// runs that could introduce import cycles.
	generatedFiles := make(map[string]bool)
	generatedDirs := make(map[string]bool)
	for qualifiedName, def := range allDefs {
		pkg, typeName := definitionParts(registry, qualifiedName, def)
		outDir := filepath.Join(g.OutputDir, AIDLToGoPackage(pkg))
		fileName := AIDLToGoFileName(typeName)
		generatedFiles[filepath.Join(outDir, fileName)] = true
		if !skippedDefs[qualifiedName] {
			generatedDirs[outDir] = true
		}
	}

	// Remove stale generated files for skipped definitions, which may
	// have been written by a previous run.
	for qualifiedName, def := range allDefs {
		if !skippedDefs[qualifiedName] {
			continue
		}
		pkg, typeName := definitionParts(registry, qualifiedName, def)
		outDir := filepath.Join(g.OutputDir, AIDLToGoPackage(pkg))
		fileName := AIDLToGoFileName(typeName)
		if err := removeSkippedGeneratedFile(filepath.Join(outDir, fileName)); err != nil {
			return fmt.Errorf("removing skipped definition %s: %w", qualifiedName, err)
		}
	}

	// Collect cycle types for sub-package generation.
	g.CycleTypes = make(map[string]string)
	if hasWindowLeaf {
		g.CycleTypes[windowConfigurationIdentity] = "android.app.types"
	}
	cycleTypeCallback := func(qualifiedName, typesPkg string) {
		g.CycleTypes[qualifiedName] = typesPkg
	}

	var errs []error
	splitImports := &ImportGraph{Edges: make(map[string]map[string]bool)}
	for qualifiedName, def := range allDefs {
		if skippedDefs[qualifiedName] {
			continue
		}

		pkg, typeName := definitionParts(registry, qualifiedName, def)
		goPackage := lastPackageSegment(pkg)
		if goPackage == "" {
			goPackage = "aidl"
		}

		if hasWindowLeaf && qualifiedName == windowConfigurationIdentity {
			body, err := g.generateDefinition(def, "windowconfiguration", qualifiedName, WithImportGraph(importGraph))
			if err != nil {
				return fmt.Errorf("generating shared WindowConfiguration body: %w", err)
			}
			dir := filepath.Join(g.OutputDir, windowConfigurationGoPackage)
			const filename = "windowconfiguration.go"
			if err := writeOutputFile(dir, filename, body); err != nil {
				return fmt.Errorf("writing shared WindowConfiguration body: %w", err)
			}
			generatedFiles[filepath.Join(dir, filename)] = true
			generatedDirs[dir] = true
		}

		src, err := g.generateDefinition(def, goPackage, qualifiedName,
			WithImportGraph(importGraph),
			WithCycleTypeCallback(cycleTypeCallback),
			windowPlan,
		)
		if err != nil {
			if g.SkipErrors {
				errs = append(errs, fmt.Errorf("generating %s: %w", qualifiedName, err))
				continue
			}
			return fmt.Errorf("generating %s: %w", qualifiedName, err)
		}

		if src == nil {
			continue
		}
		if err := recordSplitImports(splitImports, pkg, src); err != nil {
			return err
		}

		outDir := filepath.Join(g.OutputDir, AIDLToGoPackage(pkg))
		fileName := AIDLToGoFileName(typeName)

		if err := writeOutputFile(outDir, fileName, src); err != nil {
			if g.SkipErrors {
				errs = append(errs, fmt.Errorf("writing %s/%s: %w", outDir, fileName, err))
				continue
			}
			return fmt.Errorf("writing %s/%s: %w", outDir, fileName, err)
		}
	}

	// Generate "types" sub-packages for empty parcelables that were
	// redirected to break import cycles.
	// Generate cycle types iteratively. Each round may discover new
	// types (via cycleTypeCallback during generation with strict SCC).
	// Loop until no new types are discovered.
	generatedCycleTypes := make(map[string]bool)
	for {
		expandedCycleTypes := g.expandCycleTypes(registry)

		newTypes := false
		for qualifiedName, typesPkg := range expandedCycleTypes {
			if generatedCycleTypes[qualifiedName] {
				continue
			}
			generatedCycleTypes[qualifiedName] = true
			newTypes = true

			def, ok := registry.Lookup(qualifiedName)
			if !ok {
				continue
			}
			goTypeName := AIDLToGoName(def.GetName())
			outDir := filepath.Join(g.OutputDir, AIDLToGoPackage(typesPkg))
			fileName := strings.ToLower(goTypeName) + ".go"

			src, err := g.generateCycleTypeSource(qualifiedName, typesPkg, registry, importGraph, cycleTypeCallback, nil, nil, windowPlan)
			if err != nil {
				return fmt.Errorf("generating cycle copy %s: %w", qualifiedName, err)
			}
			// Native parcelables ship their split copy from native_impls.
			if src == nil {
				continue
			}
			if err := recordSplitImports(splitImports, typesPkg, src); err != nil {
				return err
			}

			generatedFiles[filepath.Join(outDir, fileName)] = true
			generatedDirs[outDir] = true

			if err := writeOutputFile(outDir, fileName, src); err != nil {
				if g.SkipErrors {
					errs = append(errs, fmt.Errorf("writing cycle type %s: %w", qualifiedName, err))
					continue
				}
				return fmt.Errorf("writing cycle type %s: %w", qualifiedName, err)
			}
		}

		if !newTypes {
			break
		}
	}
	// The first pass establishes actual package edges without optional Java redirects.
	// Re-emit in stable order so each accepted redirect is visible to the next one.
	copies := g.expandCycleTypes(registry)
	splitOwners := resolvedCycleOwners(registry, copies)
	names := make([]string, 0, len(copies))
	for name := range copies {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		typesPkg := copies[name]
		src, err := g.generateCycleTypeSource(name, typesPkg, registry, importGraph, cycleTypeCallback, splitImports, splitOwners, windowPlan)
		if err != nil {
			return fmt.Errorf("generating cycle copy %s: %w", name, err)
		}
		if src == nil {
			continue
		}
		def, _ := registry.Lookup(name)
		if err := writeOutputFile(filepath.Join(g.OutputDir, AIDLToGoPackage(typesPkg)), strings.ToLower(AIDLToGoName(def.GetName()))+".go", src); err != nil {
			return fmt.Errorf("writing cycle copy %s: %w", name, err)
		}
	}

	// Note: types sub-packages contain copies of cycle-blocked types
	// for cross-package use. The parent package retains its copy for
	// intra-package references. Both exist intentionally — they are
	// separate Go types used in different import contexts.

	// Remove stale generated files and subdirectories from previous
	// runs. Stale files can introduce import cycles when a previously
	// generated type referenced a cross-package type that no longer
	// exists in the spec.
	for dir := range generatedDirs {
		hasAncestor := false
		for parent := filepath.Dir(dir); parent != dir; parent = filepath.Dir(parent) {
			if generatedDirs[parent] {
				hasAncestor = true
				break
			}
			if parent == filepath.Dir(parent) {
				break
			}
		}
		if hasAncestor {
			continue
		}
		if err := removeStaleGeneratedFiles(dir, generatedFiles, generatedDirs); err != nil {
			return fmt.Errorf("cleaning generated files in %s: %w", dir, err)
		}
	}

	// Copy hand-written native parcelable implementations from
	// NativeImplsDir into OutputDir, preserving directory structure.
	if g.NativeImplsDir != "" {
		if err := g.copyNativeImpls(); err != nil {
			return fmt.Errorf("copying native impls: %w", err)
		}
	}

	return errors.Join(errs...)
}

// copyNativeImpls walks NativeImplsDir and copies each .go file into the
// corresponding location under OutputDir, creating directories as needed.
func (g *Generator) copyNativeImpls() error {
	return filepath.Walk(g.NativeImplsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		rel, err := filepath.Rel(g.NativeImplsDir, path)
		if err != nil {
			return fmt.Errorf("computing relative path for %s: %w", path, err)
		}
		dst := filepath.Join(g.OutputDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("creating directory for %s: %w", dst, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", dst, err)
		}
		return nil
	})
}

// expandCycleTypes takes the initial set of cycle types and expands it
// to include all co-package type dependencies. When a type `T` in package
// `P` is moved to `P.types`, any types from `P` that `T` references must
// also be in `P.types` (otherwise `P.types` would import `P`, recreating
// the cycle).
func (g *Generator) expandCycleTypes(
	registry *resolver.TypeRegistry,
) map[string]string {
	result := make(map[string]string)
	for k, v := range g.CycleTypes {
		result[k] = v
	}

	// Build a map from original package → types sub-package.
	pkgToTypes := make(map[string]string)
	for qn, typesPkg := range result {
		def, ok := registry.Lookup(qn)
		if !ok {
			continue
		}
		origPkg, _ := definitionParts(registry, qn, def)
		pkgToTypes[origPkg] = typesPkg
	}

	// Iteratively expand until no new types are added.
	allDefs := registry.All()
	changed := true
	for changed {
		changed = false
		for qn, typesPkg := range result {
			def, ok := registry.Lookup(qn)
			if !ok {
				continue
			}
			origPkg, _ := definitionParts(registry, qn, def)

			// Find types referenced by this definition, including
			// JavaWireFormat delegate/typed_object GoType references
			// which generate struct fields in the types sub-package.
			typeNames := collectTypeNamesForCycleExpansion(def)
			for _, tn := range typeNames {
				// Resolve to see if it's in the same original package.
				resolvedQN := resolveTypeQN(tn, origPkg, registry)
				if resolvedQN == "" {
					continue
				}
				resolvedDef, ok := allDefs[resolvedQN]
				if !ok {
					continue
				}
				resolvedPkg, _ := definitionParts(registry, resolvedQN, resolvedDef)
				if resolvedPkg != origPkg {
					continue // different package — not a co-package dependency
				}
				// Skip interfaces — they stay in the original package.
				if _, isIface := resolvedDef.(*parser.InterfaceDecl); isIface {
					continue
				}
				if _, exists := result[resolvedQN]; !exists {
					result[resolvedQN] = typesPkg
					changed = true
				}
			}
			_ = typesPkg
		}
	}

	return result
}

// resolveTypeQN resolves a type name to its qualified name using the registry.
func resolveTypeQN(
	typeName string,
	currentPkg string,
	registry *resolver.TypeRegistry,
) string {
	r := TypeRefResolver{Registry: registry, CurrentPkg: currentPkg}
	return r.resolveUserQualifiedName(typeName)
}

// generateCycleTypeSource generates Go source for a type in a "types"
// sub-package. For types with fields, it uses the existing generators
// with no import graph (types-only graph is acyclic). For empty types,
// it generates a minimal stub.
func (g *Generator) generateCycleTypeSource(
	qualifiedName string,
	typesPkg string,
	registry *resolver.TypeRegistry,
	importGraph *ImportGraph,
	cycleTypeCallback func(string, string),
	projected *ImportGraph,
	splitOwners map[string]string,
	windowPlan GenOption,
) ([]byte, error) {
	def, ok := registry.Lookup(qualifiedName)
	if !ok {
		return nil, fmt.Errorf("missing canonical declaration %s for %s", qualifiedName, typesPkg)
	}
	if parc, ok := def.(*parser.ParcelableDecl); ok && parc.NativeParcelable {
		return nil, nil
	}

	goPackage := "types"
	origPkg, _ := definitionParts(registry, qualifiedName, def)

	if iface, isIface := def.(*parser.InterfaceDecl); isIface && !splitInterfaceHasStableSignature(iface, origPkg, registry, importGraph) {
		return generateCycleInterfaceDefinition(iface, goPackage), nil
	}

	// Use the ORIGINAL package as CurrentPkg so that co-package type
	// references resolve as same-package (no import).
	// For types sub-packages, ALL cross-package imports within the SCC
	// must go through types sub-packages (not just back-edges), because
	// any path through the SCC can create cycles when the types
	// sub-package is a node. Use a "strict" graph that treats all
	// intra-SCC edges as cycle-causing.
	strictGraph := importGraph.StrictForSCC(origPkg)
	if projected != nil {
		copy := *strictGraph
		strictGraph = &copy
		strictGraph.SplitImports = projected
		strictGraph.SplitSource = AIDLToGoPackage(typesPkg)
		strictGraph.SplitTargets = g.CycleTypes
	}
	src, err := g.generateDefinition(def, goPackage, qualifiedName,
		WithCurrentPkg(origPkg),
		WithRegistry(registry),
		WithImportGraph(strictGraph),
		WithCycleTypeCallback(cycleTypeCallback),
		windowPlan,
	)
	if err == nil && projected != nil {
		if _, ok := def.(*parser.ParcelableDecl); ok {
			canonical, canonicalErr := g.generateDefinition(def, lastPackageSegment(origPkg), qualifiedName, WithImportGraph(importGraph), windowPlan)
			if canonicalErr != nil {
				return nil, canonicalErr
			}
			err = verifyCycleParity(canonical, src, splitOwners)
		}
	}
	return src, err
}

// resolvedCycleOwners maps only symbols actually emitted in the split plan.
//
// Example: a split IIntentReceiver and its proxy constructor retain canonical identity.
func resolvedCycleOwners(
	registry *resolver.TypeRegistry,
	copies map[string]string,
) map[string]string {
	owners := make(map[string]string, len(copies))
	for identity, splitPkg := range copies {
		def, ok := registry.Lookup(identity)
		if !ok {
			continue
		}
		ownerPkg, relative := definitionParts(registry, identity, def)
		owner := goModulePath + "/" + AIDLToGoPackage(ownerPkg)
		prefix := goModulePath + "/" + AIDLToGoPackage(splitPkg) + "."
		name := AIDLToGoName(relative)
		owners[prefix+name] = owner
		if _, ok := def.(*parser.InterfaceDecl); ok {
			proxyName := name
			if len(name) >= 2 && name[0] == 'I' && name[1] >= 'A' && name[1] <= 'Z' {
				proxyName = name[1:]
			}
			owners[prefix+"New"+proxyName+"Proxy"] = owner
		}
	}
	return owners
}

// recordSplitImports records imports from the conservative emission pass.
//
// Example: a leaf type in app/types still inherits that package's other imports.
func recordSplitImports(graph *ImportGraph, pkg string, src []byte) error {
	file, err := goparser.ParseFile(token.NewFileSet(), pkg, src, goparser.ImportsOnly)
	if err != nil {
		return fmt.Errorf("parsing imports of %s: %w", pkg, err)
	}
	from := AIDLToGoPackage(pkg)
	if graph.Edges[from] == nil {
		graph.Edges[from] = make(map[string]bool)
	}
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return err
		}
		if target, ok := strings.CutPrefix(path, goModulePath+"/"); ok {
			graph.Edges[from][target] = true
		}
	}
	return nil
}

// splitInterfaceHasStableSignature checks whether an owner and split proxy
// can share method types without importing another package in their cycle.
//
// Example: ICancellationSignal has only a void method and is safe to copy.
func splitInterfaceHasStableSignature(
	iface *parser.InterfaceDecl,
	owner string,
	registry *resolver.TypeRegistry,
	graph *ImportGraph,
) bool {
	for _, name := range collectTypeNames(iface) {
		qualified := resolveTypeQN(name, owner, registry)
		def, ok := registry.Lookup(qualified)
		if !ok {
			continue
		}
		pkg, _ := definitionParts(registry, qualified, def)
		if pkg == owner || graph.SameSCC(owner, pkg) {
			return false
		}
	}
	return true
}

// generateCycleInterfaceDefinition emits a Binder carrier for a split interface.
// TODO: share cycle-sensitive method declarations through cycle-free ownership.
//
// Example: a remote callback parameter retains its Binder without importing its owner.
func generateCycleInterfaceDefinition(
	iface *parser.InterfaceDecl,
	goPackage string,
) []byte {
	f := NewGoFile(goPackage)
	f.AddImport("github.com/AndroidGoLab/binder/binder", "")

	goName := deriveInterfaceName(iface.IntfName)

	f.P("// Code generated by aidlgen. DO NOT EDIT.")
	f.P("")
	f.P("type %s interface {", goName)
	f.P("	AsBinder() binder.IBinder")
	f.P("}")
	writeProxyStruct(f, goName, deriveProxyName(goName))

	src, err := f.Bytes()
	if err != nil {
		return nil
	}
	return src
}

// deriveInterfaceName converts an AIDL interface name to a Go interface name.
// "IServiceManager" → "IServiceManager" (kept as-is since it's already exported).
func deriveInterfaceName(aidlName string) string {
	return AIDLToGoName(aidlName)
}


// detectGoNameCollisions finds definitions that would produce the same Go
// type name within the same Go package. When a collision is detected, the
// empty (forward-declared) definition is marked for skipping. If both are
// non-empty, the nested one (containing ".") is skipped.
func (g *Generator) detectGoNameCollisions(
	allDefs map[string]parser.Definition,
) map[string]bool {
	type entry struct {
		qualifiedName string
		def           parser.Definition
	}
	// Key: "goPkgPath/GoTypeName"
	seen := map[string]entry{}
	skipped := map[string]bool{}

	for qualifiedName, def := range allDefs {
		pkg, typeName := definitionParts(g.Resolver.Registry, qualifiedName, def)
		goPkgPath := AIDLToGoPackage(pkg)
		goTypeName := AIDLToGoName(typeName)
		key := goPkgPath + "/" + goTypeName

		prev, exists := seen[key]
		if !exists {
			seen[key] = entry{qualifiedName, def}
			continue
		}

		// Collision detected. Skip whichever is empty/forward-declared.
		prevEmpty := isEmptyParcelable(prev.def)
		currEmpty := isEmptyParcelable(def)
		switch {
		case currEmpty && !prevEmpty:
			skipped[qualifiedName] = true
		case prevEmpty && !currEmpty:
			skipped[prev.qualifiedName] = true
			seen[key] = entry{qualifiedName, def}
		case strings.Contains(def.GetName(), "."):
			// Both non-empty or both empty: skip the nested type.
			skipped[qualifiedName] = true
		default:
			skipped[prev.qualifiedName] = true
			seen[key] = entry{qualifiedName, def}
		}
	}

	return skipped
}

// isEmptyParcelable returns true if the definition is a parcelable with
// no fields, constants, or nested types.
func isEmptyParcelable(def parser.Definition) bool {
	parcDecl, ok := def.(*parser.ParcelableDecl)
	if !ok {
		return false
	}
	return len(parcDecl.Fields) == 0 && len(parcDecl.Constants) == 0 && len(parcDecl.NestedTypes) == 0
}

// GenerateAllSmokeTests generates smoke_test.go files for all packages
// that contain interface definitions. Each file contains one test function
// per proxy type in the package. Only interfaces whose generated proxy
// file exists in the output directory are included.
func (g *Generator) GenerateAllSmokeTests() (_err error) {
	registry := g.Resolver.Registry
	allDefs := registry.All()

	// Group interfaces by AIDL package, filtering to those with
	// successfully generated proxy files.
	pkgInterfaces := make(map[string][]*parser.InterfaceDecl)
	for qualifiedName, def := range allDefs {
		iface, ok := def.(*parser.InterfaceDecl)
		if !ok {
			continue
		}

		pkg, typeName := definitionParts(registry, qualifiedName, def)
		outDir := filepath.Join(g.OutputDir, AIDLToGoPackage(pkg))
		fileName := AIDLToGoFileName(typeName)
		proxyFile := filepath.Join(outDir, fileName)
		if _, err := os.Stat(proxyFile); err != nil {
			continue
		}

		pkgInterfaces[pkg] = append(pkgInterfaces[pkg], iface)
	}

	var errs []error
	for pkg, interfaces := range pkgInterfaces {
		goPackage := lastPackageSegment(pkg)
		if goPackage == "" {
			goPackage = "aidl"
		}

		src, err := GenerateSmokeTests(interfaces, goPackage)
		if err != nil {
			if g.SkipErrors {
				errs = append(errs, fmt.Errorf("generating smoke tests for %s: %w", pkg, err))
				continue
			}
			return fmt.Errorf("generating smoke tests for %s: %w", pkg, err)
		}

		outDir := filepath.Join(g.OutputDir, AIDLToGoPackage(pkg))
		if err := writeOutputFile(outDir, "smoke_test.go", src); err != nil {
			if g.SkipErrors {
				errs = append(errs, fmt.Errorf("writing smoke tests for %s: %w", pkg, err))
				continue
			}
			return fmt.Errorf("writing smoke tests for %s: %w", pkg, err)
		}
	}

	return errors.Join(errs...)
}

// windowConfigurationIdentity names the Android Parcelable using shared codec ownership.
//
// Example: Configuration delegates to it without importing the android.app cycle.
const windowConfigurationIdentity = "android.app.WindowConfiguration"

// windowConfigurationGoPackage is the leaf package owning the shared codec.
//
// Example: the canonical and split Android app packages alias this type.
const windowConfigurationGoPackage = "android/app/windowconfiguration"

// windowConfigurationAlias exposes the shared generated codec in an owning package.
//
// Example: existing references to app.WindowConfiguration keep compiling.
func windowConfigurationAlias(goPackage string) ([]byte, error) {
	f := NewGoFile(goPackage)
	f.AddImport(goModulePath+"/"+windowConfigurationGoPackage, "")
	f.P("// Code generated by aidlgen. DO NOT EDIT.")
	f.P("")
	f.P("// WindowConfiguration is Android's unframed window bounds and state.")
	f.P("//")
	f.P("// Example: Configuration writes this body before its sequence fields.")
	f.P("type WindowConfiguration = windowconfiguration.WindowConfiguration")
	return f.Bytes()
}

// generateDefinition dispatches to the appropriate generator for a definition.
func (g *Generator) generateDefinition(
	def parser.Definition,
	goPackage string,
	qualifiedName string,
	extraOptions ...GenOption,
) ([]byte, error) {
	ownership := applyGenOptions(extraOptions)
	if qualifiedName == windowConfigurationIdentity && ownership.windowConfigurationLeaf {
		return windowConfigurationAlias(goPackage)
	}
	if decl, ok := def.(*parser.ParcelableDecl); ok {
		for _, field := range decl.JavaWireFormat {
			if field.WriteMethod != "delegate" || field.GoType != windowConfigurationIdentity {
				continue
			}
			owner, found := g.Resolver.Registry.Lookup(windowConfigurationIdentity)
			body, parcelable := owner.(*parser.ParcelableDecl)
			if ownership.windowConfigurationSkipped || !found || !parcelable || len(body.JavaWireFormat) == 0 {
				return nil, fmt.Errorf("%s.%s requires a modeled %s codec", qualifiedName, field.Name, windowConfigurationIdentity)
			}
		}
	}
	registry := g.Resolver.Registry
	aidlPkg, typeName := definitionParts(registry, qualifiedName, def)
	baseOpts := []GenOption{WithRegistry(registry), WithCurrentPkg(aidlPkg), WithCurrentDef(qualifiedName)}
	baseOpts = append(baseOpts, extraOptions...)
	// Carry the one confined classification into every emitted wire position.
	//
	// Example: a proxy and its request parcelable agree on nominal identities.
	baseOpts = append(baseOpts, func(opts *GenOptions) { opts.IncompleteCodecs = g.IncompleteCodecs })
	// Example: emit the scanner envelope only for validated native input positions.
	baseOpts = append(baseOpts, func(opts *GenOptions) { opts.NativeScannerInputs = g.NativeScannerInputs })
	switch d := def.(type) {
	case *parser.InterfaceDecl:
		copy := *d
		copy.IntfName = typeName
		return GenerateInterface(&copy, goPackage, qualifiedName, baseOpts...)
	case *parser.ParcelableDecl:
		copy := *d
		copy.ParcName = typeName
		return GenerateParcelable(&copy, goPackage, qualifiedName, baseOpts...)
	case *parser.EnumDecl:
		copy := *d
		copy.EnumName = typeName
		return GenerateEnum(&copy, goPackage, baseOpts...)
	case *parser.UnionDecl:
		copy := *d
		copy.UnionName = typeName
		return GenerateUnion(&copy, goPackage, qualifiedName, baseOpts...)
	default:
		return nil, fmt.Errorf("unsupported definition type %T", def)
	}
}

// definitionParts returns the recorded AIDL package and relative type name.
//
// Example: Vendor.Pkg.outer.Inner belongs to Vendor.Pkg as outer.Inner.
func definitionParts(
	registry *resolver.TypeRegistry,
	qualifiedName string,
	def parser.Definition,
) (string, string) {
	if pkg, typeName, ok := registry.TypeBoundary(qualifiedName); ok {
		return pkg, typeName
	}
	return packageFromDef(qualifiedName, def.GetName()), def.GetName()
}

// writeOutputFile creates the directory and writes the file.
func writeOutputFile(
	dir string,
	fileName string,
	src []byte,
) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating directory %s: %w", dir, err)
	}

	filePath := filepath.Join(dir, fileName)
	if err := os.WriteFile(filePath, src, 0o644); err != nil {
		return fmt.Errorf("writing file %s: %w", filePath, err)
	}

	return nil
}

// validateDocument runs semantic validation on a parsed AIDL document
// using the resolver's type registry for type lookup.
func (g *Generator) validateDocument(
	doc *parser.Document,
) []error {
	registry := g.Resolver.Registry
	lookupType := func(qualifiedName string) bool {
		_, ok := registry.Lookup(qualifiedName)
		return ok
	}
	return validate.Validate(doc, lookupType)
}

// lastPackageSegment returns the last segment of a dotted package name.
// "android.os" -> "os"
func lastPackageSegment(pkg string) string {
	for i := len(pkg) - 1; i >= 0; i-- {
		if pkg[i] == '.' {
			return pkg[i+1:]
		}
	}
	return pkg
}

// packageFromQualified extracts the package from a fully qualified name,
// assuming the type name is a single non-dotted identifier.
// "android.os.IServiceManager" -> "android.os"
func packageFromQualified(qualifiedName string) string {
	for i := len(qualifiedName) - 1; i >= 0; i-- {
		if qualifiedName[i] == '.' {
			return qualifiedName[:i]
		}
	}
	return ""
}

// packageFromDef extracts the package from a fully qualified name using
// the definition's own name to determine where the package boundary is.
// This handles nested types correctly:
//
//	qualifiedName="android.view.accessibility.AccessibilityWindowInfo.WindowListSparseArray"
//	defName="AccessibilityWindowInfo.WindowListSparseArray"
//	-> "android.view.accessibility"
func packageFromDef(
	qualifiedName string,
	defName string,
) string {
	if len(defName) >= len(qualifiedName) {
		return ""
	}

	// qualifiedName = pkg + "." + defName
	pkg := qualifiedName[:len(qualifiedName)-len(defName)]
	pkg = strings.TrimRight(pkg, ".")
	return pkg
}

// windowConfigurationOwnership carries the decision made by one aggregate invocation.
//
// Example: detecting an import graph alone does not authorize a shared leaf.
type windowConfigurationOwnership struct {
	emitLeaf bool
	skipped  bool
}

// apply makes the resolved ownership available to one generator call.
//
// Example: both split passes receive the same leaf decision.
func (p windowConfigurationOwnership) apply(opts *GenOptions) {
	opts.windowConfigurationLeaf = p.emitLeaf
	opts.windowConfigurationSkipped = p.skipped
}
