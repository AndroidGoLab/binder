// Command spec2cli reads YAML spec files (produced by aidl2spec) and
// generates registry_gen.go and commands_gen.go for the bindercli tool.
// It replaces genbindercli, which scanned Go AST instead of specs.
//
// Usage:
//
//	spec2cli -specs specs/ -output cmd/bindercli/ -native-impls native_impls/
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/format"
	goparser "go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/AndroidGoLab/binder/tools/pkg/codegen"
	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

const (
	modulePath = codegen.BinderModulePath

	// legacyInterfaceType is the legacy spelling of "any" produced by
	// the codegen library for unresolvable types. Spelled as a
	// concatenation so that automated sweeps do not break source
	// scanning logic that must still match existing generated code.
	legacyInterfaceType = "interface" + "{}"

	// svcProxyVarPrefix identifies a typed proxy call in an emitted command.
	//
	// Example: svcProxy.GetServices(ctx) selects the GetServices command.
	svcProxyVarPrefix = "svcProxy."
)

// primitiveTypes maps Go type names to cobra flag helpers.
var primitiveTypes = map[string]flagInfo{
	"string":  {FlagMethod: "String", GetMethod: "GetString", ZeroVal: `""`},
	"bool":    {FlagMethod: "Bool", GetMethod: "GetBool", ZeroVal: "false"},
	"int32":   {FlagMethod: "Int32", GetMethod: "GetInt32", ZeroVal: "0"},
	"int64":   {FlagMethod: "Int64", GetMethod: "GetInt64", ZeroVal: "0"},
	"float32": {FlagMethod: "Float32", GetMethod: "GetFloat32", ZeroVal: "0"},
	"float64": {FlagMethod: "Float64", GetMethod: "GetFloat64", ZeroVal: "0"},
	"byte":    {FlagMethod: "Uint8", GetMethod: "GetUint8", ZeroVal: "0"},
	"uint16":  {FlagMethod: "Uint16", GetMethod: "GetUint16", ZeroVal: "0"},
}

// primitiveArrayElemTypes lists element types that can appear in
// comma-separated array flags.
var primitiveArrayElemTypes = map[string]struct{}{
	"int32":   {},
	"int64":   {},
	"bool":    {},
	"float32": {},
	"float64": {},
}

type flagInfo struct {
	FlagMethod string
	GetMethod  string
	ZeroVal    string
}

// interfaceInfo holds metadata for one AIDL interface, derived from specs.
type interfaceInfo struct {
	Descriptor       string
	ProxyConstructor string // e.g. "NewActivityManagerProxy"
	ProxyType        string // e.g. "ActivityManagerProxy"
	ImportPath       string // e.g. "github.com/AndroidGoLab/binder/android/app"
	PkgName          string // e.g. "app"
	Methods          []methodInfo
}

// methodInfo retains a proxy method's command inputs and result formatting.
//
// Example: TaskDescriptionIcon displays presence rather than a Bitmap value.
type methodInfo struct {
	Name                string
	Params              []paramInfo // excluding ctx
	ReturnType          string      // empty if error-only
	DisplayModePresence bool
	BitmapPresence      bool
	BitmapInput         bitmapCommandInput
}

// bitmapCommandInput describes the admitted Bitmap input for a scoped command.
//
// Example: an assist notification can send an explicitly absent screenshot.
type bitmapCommandInput int

const (
	// bitmapCommandDefault leaves the ordinary command path unchanged.
	//
	// Example: GetTaskDescriptionIcon has no Bitmap input.
	bitmapCommandDefault bitmapCommandInput = iota
	// bitmapCommandExplicitNull admits a typed null but not a present body.
	//
	// Example: --screenshot-null reports an absent screenshot.
	bitmapCommandExplicitNull
	// bitmapCommandUnsupported rejects the call without opening Binder.
	//
	// Example: IPlayerService.setIcon requires an unencodable Bitmap.
	bitmapCommandUnsupported
)

// paramInfo records the proxy's argument shape and CLI input policy.
//
// Example: an OUT argument is allocated locally rather than exposed as a flag.
type paramInfo struct {
	Name                    string
	Type                    string
	Ref                     *spec.TypeRef
	IsOut                   bool // true for "out" params — returned as results, no CLI flag
	IsDestination           bool // true for "out" and "inout" params — returned as results
	RequiredScannerSettings bool
	BitmapNullFlag          bool
}

// structField describes one field inside a known struct type.
type structField struct {
	Name string
	Type string
	Ref  *spec.TypeRef
}

// structInfo holds metadata for a known parcelable struct.
type structInfo struct {
	Fields     []structField
	ImportPath string
	PkgName    string
	Promoted   bool // true if promoted from knownGoTypes (not in spec)
}

// typeKind classifies a parameter type for code generation.
type typeKind int

const (
	kindUnsupported typeKind = iota
	kindPrimitive
	kindPrimitiveArray    // []byte, []string, []int32, etc.
	kindStruct            // known parcelable struct
	kindEnum              // type Foo int32
	kindBinderIBinder     // binder.IBinder
	kindInterface         // any
	kindInterfaceType     // IFoo or pkg.IFoo (AIDL interface)
	kindNullable          // *T where T is supported
	kindMap               // map[K]V
	kindComplexArray      // []SomeStruct, []any, etc.
	kindNullablePrimitive // *int32, *string, etc.
)

// knownStructs maps "importPath:TypeName" -> structInfo.
var knownStructs map[string]*structInfo

// knownEnums maps "importPath:TypeName" -> true.
var knownEnums map[string]bool

// knownServiceNames maps AIDL interface descriptors to their well-known
// Android ServiceManager names.
var knownServiceNames map[string]string

// knownInterfaces maps AIDL descriptors to interfaceInfo, used for
// resolving interface types (kindInterfaceType) in other packages.
var knownInterfaces map[string]*interfaceInfo

// knownInterfaceGoTypes maps "importPath:GoTypeName" -> true for every
// known interface. Used by classifyType/classifyFieldType to verify
// that an AIDL-named type actually has generated Go code before
// returning kindInterfaceType.
var knownInterfaceGoTypes map[string]bool

// knownGoProxyMethods maps "importPath:MethodName" -> param count
// (excluding ctx) for every method found on proxy types in the Go
// source. A value of -1 means the method exists but param count
// could not be determined.
var knownGoProxyMethods map[string]int

// knownGoProxyConstructors maps "importPath:NewFooProxy" -> true for
// every proxy constructor found in the Go source.
var knownGoProxyConstructors map[string]bool

// goProxyMethodsWithInterfaceParams maps "importPath:MethodName" -> true
// for proxy methods that have at least one parameter using any or
// []any in the Go source.
var goProxyMethodsWithInterfaceParams map[string]bool

// proxyParamImports records the actual package of a qualified proxy parameter.
//
// Example: a cycle-redirected Session2Token comes from media/types.
var proxyParamImports map[string]proxyParamSignature

// proxyParamSignature retains the emitted type spellings and their imported packages.
//
// Example: []types.Session2Token uses the actual proxy import, not the AIDL package name.
type proxyParamSignature struct {
	Types   []string
	Imports map[string]string
}

// cliParamPackages stores Go import overrides without modifying canonical AIDL bindings.
//
// Example: a cycle-redirected parameter keeps its android.media.Session2Token binding.
var cliParamPackages map[*spec.TypeRef]string

// proxyImports resolves the aliases used by generated Go proxy signatures.
//
// Example: media types redirected for cycle breaking retain their exact import path.
func proxyImports(path string, source []byte) map[string]string {
	if !bytes.Contains(source, []byte("Proxy)")) {
		return nil
	}
	file, err := goparser.ParseFile(token.NewFileSet(), path, source, goparser.ImportsOnly)
	if err != nil {
		return nil
	}
	result := make(map[string]string, len(file.Imports))
	for _, item := range file.Imports {
		imported, err := strconv.Unquote(item.Path.Value)
		if err != nil {
			continue
		}
		alias := filepath.Base(imported)
		if item.Name != nil {
			alias = item.Name.Name
		}
		result[alias] = imported
	}
	return result
}

// bindProxyParamPackages uses the emitted Go import for cycle-redirected nominal parameters.
//
// Example: a canonical Session2Token list binds to the media/types slice in the proxy.
func bindProxyParamPackages(method *methodInfo, iface *interfaceInfo) {
	signature := proxyParamImports[iface.ImportPath+":"+iface.ProxyType+":"+method.Name]
	if len(signature.Types) != len(method.Params) {
		return
	}
	for i, param := range method.Params {
		ref := param.Ref
		if strings.HasPrefix(param.Type, "[]") {
			ref = arrayElementRef(ref)
		}
		if ref == nil || ref.Binding == nil {
			continue
		}
		goType := signature.Types[i]
		base := typeBaseName(goType)
		if base != codegen.AIDLToGoName(ref.Binding.Type) {
			continue
		}
		// Keep the proxy's slice/pointer envelope, replacing only its local alias.
		qualified := base
		if alias := typePkgAlias(goType); alias != "" {
			qualified = alias + "." + base
		}
		if incompleteCLIParcelables[ref.Binding.Canonical] {
			method.Params[i].Type = strings.TrimSuffix(goType, qualified) + base
		}
		canonicalPkg := modulePath + "/" + codegen.AIDLToGoPackage(ref.Binding.Package)
		imported := signature.Imports[typePkgAlias(goType)]
		if imported == canonicalPkg+"/types" {
			cliParamPackages[ref] = imported
		}
	}
}

// knownGoTypes maps "importPath:TypeName" -> true for every type
// declaration found in Go source files. Used to validate that spec
// types (structs, enums) actually exist in Go code.
var knownGoTypes map[string]string

// typeByShortName maps a bare Go type name (e.g. "AttributionSource")
// to its full key "importPath:TypeName". This enables cross-package
// type resolution when a method parameter references a type defined in
// a different package. When multiple packages define the same short
// name, the entry is set to "" (ambiguous) and resolution falls back
// to same-package or promoted types.
var typeByShortName map[string]string

func main() {
	specsDir := flag.String("specs", "specs/", "Directory containing spec YAML files")
	outputDir := flag.String("output", "cmd/bindercli/", "Output directory for generated files")
	nativeImplsDir := flag.String("native-impls", "", "Directory containing hand-written native parcelable implementations")
	flag.Parse()

	if err := run(*specsDir, *outputDir, *nativeImplsDir); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// scanGoProxyMethods scans Go source files under moduleRoot to find
// proxy constructor functions (func New*Proxy) and proxy methods
// (func (p *FooProxy) MethodName). It populates knownGoProxyMethods
// and knownGoProxyConstructors.
func scanGoProxyMethods(
	moduleRoot string,
) error {
	knownGoProxyMethods = map[string]int{}
	knownGoProxyConstructors = map[string]bool{}
	goProxyMethodsWithInterfaceParams = map[string]bool{}
	proxyParamImports = make(map[string]proxyParamSignature)
	cliParamPackages = make(map[*spec.TypeRef]string)
	knownGoTypes = map[string]string{}
	// Visit each directory before reading its entries so exclusions remain intentional.
	//
	// Example: a broken input under tools does not affect the proxy inventory.
	return filepath.WalkDir(moduleRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "vendor", "tools", "cmd", "specs":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		relDir, relErr := filepath.Rel(moduleRoot, filepath.Dir(path))
		if relErr != nil {
			return fmt.Errorf("finding proxy source path relative to %s: %w", moduleRoot, relErr)
		}
		importPath := modulePath + "/" + relDir

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(string(data), "\n")
		imports := proxyImports(path, data)

		for i, line := range lines {
			switch {
			case strings.HasPrefix(line, "func ("):
				// Proxy method: func (p *FooProxy) MethodName(
				if !strings.Contains(line, "Proxy)") {
					continue
				}
				closeParen := strings.Index(line, ")")
				if closeParen < 0 {
					continue
				}
				rest := strings.TrimSpace(line[closeParen+1:])
				openParen := strings.Index(rest, "(")
				if openParen < 0 {
					continue
				}
				methodName := strings.TrimSpace(rest[:openParen])
				if methodName == "" || methodName[0] < 'A' || methodName[0] > 'Z' {
					continue
				}

				// Count params by scanning subsequent lines.
				// Each param is on its own line; ctx is the first.
				paramCount := countMethodParams(lines, i)
				paramTypes := extractMethodParamTypes(lines, i)

				methodKey := importPath + ":" + methodName
				knownGoProxyMethods[methodKey] = paramCount
				receiver := strings.Fields(line[:closeParen])
				if len(receiver) == 3 {
					key := importPath + ":" + strings.TrimPrefix(receiver[2], "*") + ":" + methodName
					proxyParamImports[key] = proxyParamSignature{Types: paramTypes, Imports: imports}
				}
				// Check if any param uses any or []any (or legacy equivalents).
				if methodHasInterfaceParam(lines, i) {
					goProxyMethodsWithInterfaceParams[methodKey] = true
				}

			case strings.HasPrefix(line, "func "):
				// Proxy constructor: func NewFooProxy(
				rest := line[len("func "):]
				openParen := strings.Index(rest, "(")
				if openParen < 0 {
					continue
				}
				funcName := rest[:openParen]
				if strings.HasPrefix(funcName, "New") && strings.HasSuffix(funcName, "Proxy") {
					knownGoProxyConstructors[importPath+":"+funcName] = true
				}

			case strings.HasPrefix(line, "type "):
				// Type declaration: type FooType struct/int32/etc.
				rest := line[len("type "):]
				spaceIdx := strings.IndexByte(rest, ' ')
				if spaceIdx < 0 {
					continue
				}
				typeName := rest[:spaceIdx]
				if typeName == "" || typeName[0] < 'A' || typeName[0] > 'Z' {
					continue
				}
				typeKeyword := strings.TrimSpace(rest[spaceIdx+1:])
				if idx := strings.IndexByte(typeKeyword, ' '); idx >= 0 {
					typeKeyword = typeKeyword[:idx]
				}
				if idx := strings.IndexByte(typeKeyword, '{'); idx >= 0 {
					typeKeyword = typeKeyword[:idx]
				}
				knownGoTypes[importPath+":"+typeName] = typeKeyword
			}
		}
		return nil
	})
}

// countMethodParams counts the number of non-ctx parameters in a
// proxy method declaration. It scans lines starting from the func
// declaration line. Returns -1 if the count can't be determined.
func countMethodParams(
	lines []string,
	funcLineIdx int,
) int {
	// Find the opening "(" of the params (after the method name).
	line := lines[funcLineIdx]
	// The line looks like: func (p *FooProxy) MethodName(
	// Find the last "(" on the line (the param list opening).
	lastOpen := strings.LastIndex(line, "(")
	if lastOpen < 0 {
		return -1
	}

	// Check if all params are on this one line.
	paramPart := line[lastOpen+1:]
	if idx := strings.Index(paramPart, ")"); idx >= 0 {
		paramPart = strings.TrimSpace(paramPart[:idx])
		if paramPart == "" {
			return 0
		}
		count := strings.Count(paramPart, ",") + 1
		// Subtract ctx.
		if count > 0 {
			count--
		}
		return count
	}

	// Multi-line: count lines until we hit ")".
	count := 0
	// The part after "(" on the func line may contain the first param.
	if trimmed := strings.TrimSpace(paramPart); trimmed != "" {
		count++
	}
	for j := funcLineIdx + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(lines[j])
		if strings.HasPrefix(trimmed, ")") {
			break
		}
		if trimmed != "" {
			count++
		}
	}
	// Subtract ctx.
	if count > 0 {
		count--
	}
	return count
}

// extractMethodParamTypes returns the Go type strings of each non-ctx
// parameter in a proxy method declaration. Each element is the raw Go
// type text (e.g., "face.Feature", "int32", "[]common.AudioUuid").
func extractMethodParamTypes(
	lines []string,
	funcLineIdx int,
) []string {
	var types []string
	skippedCtx := false

	// Collect parameter lines.
	line := lines[funcLineIdx]
	lastOpen := strings.LastIndex(line, "(")
	if lastOpen < 0 {
		return nil
	}

	paramPart := line[lastOpen+1:]
	// Single-line case.
	if idx := strings.Index(paramPart, ")"); idx >= 0 {
		paramPart = strings.TrimSpace(paramPart[:idx])
		if paramPart == "" {
			return nil
		}
		for _, seg := range strings.Split(paramPart, ",") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			fields := strings.Fields(seg)
			if len(fields) < 2 {
				continue
			}
			goType := fields[len(fields)-1]
			if !skippedCtx {
				skippedCtx = true
				continue
			}
			types = append(types, goType)
		}
		return types
	}

	// Multi-line case.
	if trimmed := strings.TrimSpace(paramPart); trimmed != "" {
		fields := strings.Fields(strings.TrimSuffix(trimmed, ","))
		if len(fields) >= 2 {
			goType := fields[len(fields)-1]
			if !skippedCtx {
				skippedCtx = true
			} else {
				types = append(types, goType)
			}
		}
	}
	for j := funcLineIdx + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(lines[j])
		if strings.HasPrefix(trimmed, ")") {
			break
		}
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimSuffix(trimmed, ",")
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		goType := fields[len(fields)-1]
		if !skippedCtx {
			skippedCtx = true
			continue
		}
		types = append(types, goType)
	}
	return types
}

// methodHasInterfaceParam checks whether a proxy method declaration (starting
// at funcLineIdx) has any parameter typed as any (or the legacy equivalent).
func methodHasInterfaceParam(
	lines []string,
	funcLineIdx int,
) bool {
	line := lines[funcLineIdx]
	lastOpen := strings.LastIndex(line, "(")
	if lastOpen < 0 {
		return false
	}
	paramPart := line[lastOpen+1:]
	if idx := strings.Index(paramPart, ")"); idx >= 0 {
		return containsAnyType(paramPart[:idx])
	}
	for j := funcLineIdx + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(lines[j])
		if strings.HasPrefix(trimmed, ")") {
			break
		}
		if containsAnyType(trimmed) {
			return true
		}
	}
	return false
}

// containsAnyType reports whether s contains a parameter typed as "any"
// or the legacy "interface{}" spelling. We look for word-boundary patterns
// so that "any" inside identifiers (e.g. "company") does not match.
func containsAnyType(s string) bool {
	if strings.Contains(s, legacyInterfaceType) {
		return true
	}
	// Match "any" as a standalone type token: preceded by a space and
	// followed by a comma, closing paren, or space.
	for _, pat := range []string{" any,", " any)", " any "} {
		if strings.Contains(s, pat) {
			return true
		}
	}
	return false
}

func run(
	specsDir string,
	outputDir string,
	nativeImplsDir string,
) error {
	fmt.Fprintf(os.Stderr, "Reading specs from %s...\n", specsDir)
	specs, err := spec.ReadAllSpecs(specsDir)
	if err != nil {
		return fmt.Errorf("reading specs: %w", err)
	}
	packages := make([]*spec.PackageSpec, 0, len(specs))
	for _, pkg := range specs {
		packages = append(packages, pkg)
	}
	root, err := codegen.FindBinderModuleRoot()
	if err != nil {
		return fmt.Errorf("finding module root: %w", err)
	}
	if root == "" {
		return fmt.Errorf("module %s for Binder not found from the working directory", modulePath)
	}
	scannerInputs, err := codegen.ReadNativeScannerInputs(packages, nativeImplsDir, root, outputDir)
	if err != nil {
		return err
	}
	if err := normalizeCLITypeBindings(specs); err != nil {
		return fmt.Errorf("normalizing spec identities: %w", err)
	}
	incompleteCLIParcelables = codegen.IncompleteParcelables(packages, scannerInputs)
	fmt.Fprintf(os.Stderr, "Read %d package specs\n", len(specs))

	if err := scanGoProxyMethods(root); err != nil {
		return fmt.Errorf("scanning Go proxy methods: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Scanned Go proxy methods: %d\n", len(knownGoProxyMethods))

	knownStructs = map[string]*structInfo{}
	knownEnums = map[string]bool{}
	knownServiceNames = map[string]string{}
	knownInterfaces = map[string]*interfaceInfo{}
	knownInterfaceGoTypes = map[string]bool{}

	// Phase 1: collect structs, enums, and service mappings from all specs.
	for _, ps := range specs {
		importPath := modulePath + "/" + ps.GoPackage
		pkgName := filepath.Base(ps.GoPackage)

		collectStructsAndEnums(ps, importPath, pkgName)
		collectServiceMappings(ps)
	}

	// Validate spec types against actual Go source: remove structs
	// and enums that don't have corresponding Go type declarations.
	for key := range knownStructs {
		if knownGoTypes[key] == "" {
			delete(knownStructs, key)
		}
	}
	for key := range knownEnums {
		if knownGoTypes[key] == "" {
			delete(knownEnums, key)
		}
	}

	// Build cross-package type lookup: map bare Go type name to its
	// full "importPath:TypeName" key. Entries that appear in multiple
	// packages are marked ambiguous (empty string) since we cannot
	// determine which one is intended without full AIDL import context.
	typeByShortName = map[string]string{}
	for key := range knownStructs {
		parts := strings.SplitN(key, ":", 2)
		if len(parts) != 2 {
			continue
		}
		shortName := parts[1]
		if existing, ok := typeByShortName[shortName]; ok {
			if existing != key {
				typeByShortName[shortName] = "" // ambiguous
			}
		} else {
			typeByShortName[shortName] = key
		}
	}
	for key := range knownEnums {
		parts := strings.SplitN(key, ":", 2)
		if len(parts) != 2 {
			continue
		}
		shortName := parts[1]
		if existing, ok := typeByShortName[shortName]; ok {
			if existing != key {
				typeByShortName[shortName] = "" // ambiguous
			}
		} else {
			typeByShortName[shortName] = key
		}
	}

	fmt.Fprintf(os.Stderr, "Scanned struct types: %d\n", len(knownStructs))
	fmt.Fprintf(os.Stderr, "Scanned enum types: %d\n", len(knownEnums))
	fmt.Fprintf(os.Stderr, "Known service mappings: %d\n", len(knownServiceNames))

	// Phase 2: build the interface list.
	var interfaces []*interfaceInfo

	for _, ps := range specs {
		importPath := modulePath + "/" + ps.GoPackage
		pkgName := filepath.Base(ps.GoPackage)

		for _, iface := range ps.Interfaces {
			ii := convertInterfaceSpec(iface, ps.AIDLPackage, importPath, pkgName, scannerInputs)
			interfaces = append(interfaces, ii)
			knownInterfaces[ii.Descriptor] = ii

			goName := codegen.AIDLToGoName(iface.Name)
			knownInterfaceGoTypes[importPath+":"+goName] = true
		}
	}

	// Validate interface types against Go source: remove entries
	// that don't have corresponding Go type declarations.
	for key := range knownInterfaceGoTypes {
		if knownGoTypes[key] == "" {
			delete(knownInterfaceGoTypes, key)
		}
	}

	sort.Slice(interfaces, func(i, j int) bool {
		return interfaces[i].Descriptor < interfaces[j].Descriptor
	})

	// Phase 3: promote unclassified Go types.
	//
	// Some Go types exist in knownGoTypes but aren't in knownStructs,
	// knownEnums, or knownInterfaceGoTypes. These are typically Java
	// parcelables with no AIDL-defined fields (generated as empty
	// structs in Go) or cross-package interface references. Promote
	// them to the appropriate classification so they don't fall
	// through to an unhandled case.
	promotedStructs := 0
	promotedInterfaces := 0
	for key, typeKeyword := range knownGoTypes {
		if knownStructs[key] != nil || knownEnums[key] || knownInterfaceGoTypes[key] {
			continue
		}
		parts := strings.SplitN(key, ":", 2)
		if len(parts) != 2 {
			continue
		}
		importPath := parts[0]
		pkgName := filepath.Base(importPath)
		switch typeKeyword {
		case "struct":
			knownStructs[key] = &structInfo{
				ImportPath: importPath,
				PkgName:    pkgName,
				Promoted:   true,
			}
			promotedStructs++
		case "interface":
			knownInterfaceGoTypes[key] = true
			promotedInterfaces++
		}
	}
	fmt.Fprintf(os.Stderr, "Promoted unclassified Go types: %d structs, %d interfaces\n", promotedStructs, promotedInterfaces)

	// Extend typeByShortName with interfaces and promoted types that
	// were added after the initial index was built.
	for key := range knownInterfaceGoTypes {
		parts := strings.SplitN(key, ":", 2)
		if len(parts) != 2 {
			continue
		}
		shortName := parts[1]
		if existing, ok := typeByShortName[shortName]; ok {
			if existing != key {
				typeByShortName[shortName] = "" // ambiguous
			}
		} else {
			typeByShortName[shortName] = key
		}
	}
	for key := range knownStructs {
		parts := strings.SplitN(key, ":", 2)
		if len(parts) != 2 {
			continue
		}
		shortName := parts[1]
		if existing, ok := typeByShortName[shortName]; ok {
			if existing != key {
				typeByShortName[shortName] = "" // ambiguous
			}
		} else {
			typeByShortName[shortName] = key
		}
	}

	totalMethods := 0
	commandableMethods := 0
	for _, iface := range interfaces {
		for _, m := range iface.Methods {
			totalMethods++
			if allParamsSupported(m, iface) {
				commandableMethods++
			}
		}
	}

	pct := float64(0)
	if totalMethods > 0 {
		pct = float64(commandableMethods) / float64(totalMethods) * 100
	}

	fmt.Fprintf(os.Stderr, "Scanned interfaces: %d\n", len(interfaces))
	fmt.Fprintf(os.Stderr, "Total methods: %d\n", totalMethods)
	fmt.Fprintf(os.Stderr, "Generated commands for %d/%d methods (%.1f%%)\n", commandableMethods, totalMethods, pct)

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}

	if err := writeRegistryGen(outputDir, interfaces); err != nil {
		return fmt.Errorf("writing registry_gen.go: %w", err)
	}

	genPkgs, err := writeCommandsGenPackages(outputDir, interfaces)
	if err != nil {
		return fmt.Errorf("writing gen packages: %w", err)
	}

	if err := writeRegisterGen(outputDir, genPkgs); err != nil {
		return fmt.Errorf("writing register_gen.go: %w", err)
	}

	// Verify the generated code compiles. If not, identify broken
	// methods and regenerate with them excluded.
	excluded, err := verifyAndExclude(outputDir)
	if err != nil {
		return err
	}
	if excluded > 0 {
		fmt.Fprintf(os.Stderr, "Compile-check: excluded %d broken commands, regenerating...\n", excluded)
		if err := writeRegistryGen(outputDir, interfaces); err != nil {
			return fmt.Errorf("writing registry_gen.go (retry): %w", err)
		}
		genPkgs, err = writeCommandsGenPackages(outputDir, interfaces)
		if err != nil {
			return fmt.Errorf("writing gen packages (retry): %w", err)
		}
		if err := writeRegisterGen(outputDir, genPkgs); err != nil {
			return fmt.Errorf("writing register_gen.go (retry): %w", err)
		}
	}

	fmt.Fprintf(os.Stderr, "Generated gen packages and register_gen.go in %s\n", outputDir)
	return nil
}

// verifyAndExclude runs `go build` on the generated packages. If it
// fails, parses error line numbers from commands.go files inside
// gen/<pkg>/ directories, identifies the enclosing command functions,
// and marks them as excluded (via goProxyMethodsWithInterfaceParams)
// so the next generation pass skips them. Returns the number of
// methods excluded.
func verifyAndExclude(outputDir string) (_ int, resultErr error) {
	tmp, err := os.MkdirTemp("", "binder-cli-validation-")
	if err != nil {
		return 0, fmt.Errorf("creating CLI validation directory: %w", err)
	}
	// Remove the scratch link output after the check, including on compiler failure.
	//
	// Example: verification never replaces a user-built executable at module root.
	defer func() {
		if err := os.RemoveAll(tmp); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("removing CLI validation directory: %w", err))
		}
	}()
	cmd := exec.Command("go", "build", "-o", filepath.Join(tmp, "bindercli"), "./"+outputDir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, nil
	}
	fmt.Fprintf(os.Stderr, "CLI compile diagnostics:\n%s", out)
	buildErr := fmt.Errorf("building generated CLI: %w", err)

	genDir := filepath.Join(outputDir, "gen")
	genFiles := map[string][]string{}
	// Read the entire generated command inventory before attributing any error.
	//
	// Example: a missing sibling file makes even a known command diagnostic inconclusive.
	if err := filepath.WalkDir(genDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || entry.Name() != "commands.go" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		genFiles[path] = strings.Split(string(data), "\n")
		return nil
	}); err != nil {
		return 0, errors.Join(buildErr, fmt.Errorf("reading generated CLI command inventory: %w", err))
	}

	excluded := map[string]struct{}{}
	mappedDiagnostic := false
	for line := range strings.SplitSeq(string(out), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "# ") {
			mappedDiagnostic = false
			continue
		}
		// The compiler attaches "have" and "want" to the preceding type diagnostic.
		if mappedDiagnostic && (strings.HasPrefix(line, "\thave ") || strings.HasPrefix(line, "\twant ")) {
			continue
		}
		path, location, found := strings.Cut(line, ":")
		if !found {
			return 0, buildErr
		}
		source, found := genFiles[filepath.Clean(path)]
		if !found {
			return 0, buildErr
		}
		lineText, remainder, found := strings.Cut(location, ":")
		if !found {
			return 0, buildErr
		}
		columnText, message, found := strings.Cut(remainder, ":")
		if !found || strings.TrimSpace(message) == "" {
			return 0, buildErr
		}
		lineNo, lineErr := strconv.Atoi(lineText)
		column, columnErr := strconv.Atoi(columnText)
		if lineErr != nil || columnErr != nil || lineNo <= 0 || column <= 0 {
			return 0, buildErr
		}
		methodKey := findMethodKeyForLine(source, lineNo)
		if methodKey == "" {
			return 0, buildErr
		}
		excluded[methodKey] = struct{}{}
		mappedDiagnostic = true
	}
	if len(excluded) == 0 {
		return 0, buildErr
	}

	for mk := range excluded {
		fmt.Fprintf(os.Stderr, "CLI excluded %s\n", mk)
		goProxyMethodsWithInterfaceParams[mk] = true
	}

	return len(excluded), nil
}

// findMethodKeyForLine identifies the typed proxy method within one emitted command.
//
// Example: a diagnostic on the result conversion does not select the next command.
func findMethodKeyForLine(
	lines []string,
	lineNo int,
) string {
	if lineNo <= 0 || lineNo > len(lines) {
		return ""
	}

	// Emitted top-level command functions have an unindented declaration and
	// closing brace. Stay inside one of them, including the closing brace.
	start := lineNo - 1
	for start >= 0 && !strings.HasPrefix(lines[start], "func ") {
		if start != lineNo-1 && lines[start] == "}" {
			return ""
		}
		start--
	}
	if start < 0 || !strings.HasSuffix(lines[start], "() *cobra.Command {") {
		return ""
	}

	var descriptor, method string
	for i := start + 1; i < len(lines); i++ {
		line := lines[i]
		if line == "}" {
			if i < lineNo-1 || descriptor == "" || method == "" {
				return ""
			}
			lastDot := strings.LastIndexByte(descriptor, '.')
			if lastDot <= 0 || !token.IsIdentifier(descriptor[lastDot+1:]) {
				return ""
			}
			goPackage := strings.ReplaceAll(descriptor[:lastDot], ".", "/")
			goPackage = strings.ReplaceAll(goPackage, "/internal/", "/internal_/")
			return modulePath + "/" + goPackage + ":" + method
		}
		if strings.HasPrefix(line, "func ") {
			return ""
		}
		_, call, found := strings.Cut(line, "= ")
		if !found {
			continue
		}
		switch {
		case strings.HasPrefix(call, svcProxyVarPrefix):
			name, _, found := strings.Cut(strings.TrimPrefix(call, svcProxyVarPrefix), "(")
			if method != "" || !found || !token.IsIdentifier(name) {
				return ""
			}
			method = name
		case strings.HasPrefix(call, "discovery.FindWifiScanner("):
			if descriptor != "" {
				return ""
			}
			descriptor = codegen.NativeScannerDescriptor
		case strings.HasPrefix(call, "discovery.FindServiceByDescriptor("),
			strings.HasPrefix(call, "conn.FindServiceByDescriptor("):
			end := strings.LastIndexByte(call, '"')
			if end == -1 {
				return ""
			}
			start := strings.LastIndexByte(call[:end], '"')
			if start == -1 || descriptor != "" {
				return ""
			}
			descriptor = call[start+1 : end]
		}
	}
	return ""
}

// collectStructsAndEnums populates knownStructs and knownEnums from a
// package spec's parcelables and enums.
func collectStructsAndEnums(
	ps *spec.PackageSpec,
	importPath string,
	pkgName string,
) {
	for _, parc := range ps.Parcelables {
		goName := codegen.AIDLToGoName(parc.Name)
		key := importPath + ":" + goName
		si := &structInfo{
			ImportPath: importPath,
			PkgName:    pkgName,
		}
		for _, f := range parc.Fields {
			goFieldName := codegen.AIDLToGoName(f.Name)
			goFieldType := typeRefToGoType(f.Type, ps.AIDLPackage)
			si.Fields = append(si.Fields, structField{
				Name: goFieldName,
				Type: goFieldType,
				Ref:  &f.Type,
			})
		}
		knownStructs[key] = si
	}

	for _, enum := range ps.Enums {
		goName := codegen.AIDLToGoName(enum.Name)
		key := importPath + ":" + goName
		knownEnums[key] = true
	}

	// Unions are similar to structs from the CLI perspective.
	for _, union := range ps.Unions {
		goName := codegen.AIDLToGoName(union.Name)
		key := importPath + ":" + goName
		tagName := union.Name + ".Tag"
		tag := &spec.TypeRef{
			Name: tagName,
			Binding: &parser.TypeBinding{
				Canonical: ps.AIDLPackage + "." + tagName,
				Package:   ps.AIDLPackage,
				Type:      tagName,
			},
		}
		si := &structInfo{
			ImportPath: importPath,
			PkgName:    pkgName,
			Fields: []structField{{
				Name: "Tag",
				Type: typeRefToGoType(*tag, ps.AIDLPackage),
				Ref:  tag,
			}},
		}
		for _, f := range union.Fields {
			goFieldName := codegen.AIDLToGoName(f.Name)
			goFieldType := typeRefToGoType(f.Type, ps.AIDLPackage)
			si.Fields = append(si.Fields, structField{
				Name: goFieldName,
				Type: goFieldType,
				Ref:  &f.Type,
			})
		}
		knownStructs[key] = si
	}
}

// collectServiceMappings populates knownServiceNames from a package spec.
func collectServiceMappings(
	ps *spec.PackageSpec,
) {
	for _, svc := range ps.Services {
		if svc.Descriptor != "" && svc.ServiceName != "" {
			knownServiceNames[svc.Descriptor] = svc.ServiceName
		}
	}
}

// incompleteCLIParcelables identifies nominal types requiring nullable CLI inputs.
//
// Example: ProxyInfo uses a pointer even without an AIDL nullable annotation.
var incompleteCLIParcelables map[string]bool

// typeRefToGoType converts a spec.TypeRef to a Go type string,
// using the same logic as codegen.AIDLTypeToGo but working from specs.
func typeRefToGoType(
	tr spec.TypeRef,
	currentAIDLPkg string,
) string {
	if tr.Binding != nil && tr.Binding.Type != "" {
		name := codegen.AIDLToGoName(tr.Binding.Type)
		if tr.IsArray {
			return "[]" + name
		}
		if tr.IsNullable || (incompleteCLIParcelables[tr.Binding.Canonical] && tr.Binding.Canonical != codegen.NominalBitmapIdentity) || isOptionalDisplayModeCLI(&tr) {
			return "*" + name
		}
		return name
	}
	name := tr.Name
	if tr.Binding != nil && !tr.Binding.Unresolved {
		name = tr.Binding.Canonical
	}
	if name == "IBinder" && !tr.IsArray {
		return "binder.IBinder"
	}
	switch name {
	case "List", "java.util.List":
		if len(tr.TypeArgs) > 0 {
			return "[]" + typeRefToGoType(tr.TypeArgs[0], currentAIDLPkg)
		}
	case "Map", "java.util.Map":
		if len(tr.TypeArgs) >= 2 {
			return "map[" + typeRefToGoType(tr.TypeArgs[0], currentAIDLPkg) + "]" + typeRefToGoType(tr.TypeArgs[1], currentAIDLPkg)
		}
	}
	ts := typeRefToTypeSpecifier(tr)
	goType := codegen.AIDLTypeToGo(ts)

	return goType
}

// typeRefToTypeSpecifier converts a spec.TypeRef to a parser.TypeSpecifier.
func typeRefToTypeSpecifier(
	tr spec.TypeRef,
) *parser.TypeSpecifier {
	ts := &parser.TypeSpecifier{
		Name:      tr.Name,
		Binding:   tr.Binding,
		IsArray:   tr.IsArray,
		FixedSize: tr.FixedSize,
	}

	if tr.IsNullable {
		ts.Annots = append(ts.Annots, &parser.Annotation{Name: "nullable"})
	}
	for _, name := range tr.Annotations {
		ts.Annots = append(ts.Annots, &parser.Annotation{Name: name})
	}

	for _, arg := range tr.TypeArgs {
		ts.TypeArgs = append(ts.TypeArgs, typeRefToTypeSpecifier(arg))
	}

	return ts
}

// convertInterfaceSpec binds interface methods to their proxy and CLI input policy.
//
// Example: an assist notification exposes an explicit-null flag.
func convertInterfaceSpec(
	iface spec.InterfaceSpec,
	aidlPackage string,
	importPath string,
	pkgName string,
	scannerInputs codegen.NativeScannerInputs,
) *interfaceInfo {
	// The Go type name for the interface (e.g., "IActivityManager").
	goName := codegen.AIDLToGoName(iface.Name)
	// Strip the leading "I" prefix (AIDL convention) to form the
	// proxy type name. Some AIDL interfaces lack the "I" prefix
	// (e.g., "StartInstallingUpdateCallback"); use the full name.
	baseName := goName
	if len(goName) >= 2 && goName[0] == 'I' && goName[1] >= 'A' && goName[1] <= 'Z' {
		baseName = goName[1:]
	}
	proxyType := baseName + "Proxy"
	proxyConstructor := "New" + proxyType

	ii := &interfaceInfo{
		Descriptor:       iface.Descriptor,
		ProxyConstructor: proxyConstructor,
		ProxyType:        proxyType,
		ImportPath:       importPath,
		PkgName:          pkgName,
	}

	for _, m := range iface.Methods {
		mi := convertMethodSpec(m, aidlPackage)
		owner := aidlPackage + "." + iface.Name
		bindScannerCLIInput(&mi, owner, m.Name, scannerInputs)
		typedNull := codegen.BitmapTypedNull(owner, m.Name)
		mi.BitmapPresence = typedNull && isNominalBitmapCLI(&m.ReturnType, mi.ReturnType)
		for i := range mi.Params {
			p := &mi.Params[i]
			if p.IsOut || !isNominalBitmapCLI(p.Ref, p.Type) {
				continue
			}
			switch {
			case typedNull:
				p.BitmapNullFlag = true
				mi.BitmapInput = bitmapCommandExplicitNull
			case owner == "com.android.onemedia.IPlayerService" && m.Name == "setIcon":
				// Keep the command registered without advertising a nonexistent input encoding.
				mi.BitmapInput = bitmapCommandUnsupported
			}
		}
		bindProxyParamPackages(&mi, ii)
		ii.Methods = append(ii.Methods, mi)
	}

	return ii
}

// identityParamNames maps AIDL parameter names that represent caller
// identity to their expected AIDL types. These parameters are auto-filled
// by the generated Go proxy and are NOT included in the Go method signature.
// TODO: unify with codegen.identityParamNames
var identityParamNames = map[string]string{
	"callingPackage":   "String",
	"opPackageName":    "String",
	"attributionTag":   "String",
	"callingFeatureId": "String",
	"userId":           "int",
	"userHandle":       "int",
	"callingUserId":    "int",
	"callingPid":       "int",
	"appPid":           "int",
	"callingUid":       "int",
	"appUid":           "int",
}

// isIdentityParam returns true if the parameter is an identity parameter
// that should be filtered out of the Go proxy method signature.
func isIdentityParam(
	p spec.ParamSpec,
) bool {
	expectedAIDLType, ok := identityParamNames[p.Name]
	if !ok {
		return false
	}

	// Only match simple (non-array, non-generic) types.
	if p.Type.IsArray || len(p.Type.TypeArgs) > 0 {
		return false
	}

	return p.Type.Name == expectedAIDLType
}

// convertMethodSpec converts a spec.MethodSpec to a methodInfo.
func convertMethodSpec(
	m spec.MethodSpec,
	aidlPackage string,
) methodInfo {
	mi := methodInfo{
		Name: codegen.AIDLToGoName(m.Name),
	}
	var publicParams []*parser.ParamDecl
	for _, p := range m.Params {
		if !isIdentityParam(p) {
			publicParams = append(publicParams, &parser.ParamDecl{ParamName: p.Name, MinAPILevel: p.MinAPILevel, MaxAPILevel: p.MaxAPILevel})
		}
	}
	names := codegen.DisambiguatedParamNames(publicParams)

	for _, p := range m.Params {
		// Skip identity parameters that are auto-filled by the proxy.
		if isIdentityParam(p) {
			continue
		}

		goType := typeRefToGoType(p.Type, aidlPackage)
		// Use the raw AIDL param name (sanitized for Go keywords) to match
		// the generated Go proxy method signatures. The Go proxy uses
		// lowercase camelCase param names, not PascalCase.
		mi.Params = append(mi.Params, paramInfo{
			Name:          names[len(mi.Params)],
			Type:          goType,
			Ref:           &p.Type,
			IsOut:         p.Direction == spec.DirectionOut,
			IsDestination: p.Direction == spec.DirectionOut || p.Direction == spec.DirectionInOut,
		})
	}

	returnName := m.ReturnType.Name
	if m.ReturnType.Binding != nil {
		returnName = m.ReturnType.Binding.Canonical
	}
	if returnName != "" && returnName != "void" {
		mi.ReturnType = typeRefToGoType(m.ReturnType, aidlPackage)
		mi.DisplayModePresence = aidlPackage == "android.hardware.display" &&
			returnName == "android.view.Display.Mode" && !m.ReturnType.IsArray &&
			(m.Name == "getUserPreferredDisplayMode" || m.Name == "getSystemPreferredDisplayMode")
	}

	return mi
}

// isIncompleteCLIScalar identifies a single nominal parcelable.
//
// Example: Display.Mode qualifies, while Display.Mode[] does not.
func isIncompleteCLIScalar(ref *spec.TypeRef) bool {
	return ref != nil && ref.Binding != nil && !ref.IsArray && len(ref.TypeArgs) == 0 &&
		incompleteCLIParcelables[ref.Binding.Canonical]
}

// isNominalBitmapCLI identifies the scalar incomplete Bitmap with a Go value type.
//
// Example: an array of Bitmap values is not a scalar typed-null flag.
func isNominalBitmapCLI(
	ref *spec.TypeRef,
	goType string,
) bool {
	return isIncompleteCLIScalar(ref) &&
		ref.Binding.Canonical == codegen.NominalBitmapIdentity &&
		!strings.HasPrefix(goType, "*")
}

// ---- Type classification ----

// normalizeCLITypeBindings resolves legacy references before CLI generation.
//
// Example: ambiguous Item references report all candidates instead of guessing.
func normalizeCLITypeBindings(specs map[string]*spec.PackageSpec) error {
	definitions := make(map[string]*parser.TypeBinding)
	for _, ps := range specs {
		add := func(name string) {
			canonical := ps.AIDLPackage + "." + name
			definitions[canonical] = &parser.TypeBinding{Canonical: canonical, Package: ps.AIDLPackage, Type: name}
		}
		for _, d := range ps.Interfaces {
			add(d.Name)
		}
		for _, d := range ps.Parcelables {
			add(d.Name)
		}
		for _, d := range ps.Enums {
			add(d.Name)
		}
		for _, d := range ps.Unions {
			add(d.Name)
		}
	}
	names := make([]string, 0, len(definitions))
	for name := range definitions {
		names = append(names, name)
	}
	sort.Strings(names)
	var errs []error
	var visit func(string, *spec.TypeRef, bool)
	visit = func(owner string, ref *spec.TypeRef, parcelableField bool) {
		for i := range ref.TypeArgs {
			visit(owner, &ref.TypeArgs[i], false)
		}
		name := ref.Name
		if ref.Binding != nil {
			if err := ref.Binding.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid binding for %q: %w", owner, name, err))
				return
			}
			if ref.Binding.Unresolved {
				errs = append(errs, fmt.Errorf("%s: unresolved type %q; regenerate from AIDL", owner, name))
				return
			}
			name = ref.Binding.Canonical
		}
		if name == "" {
			return
		}
		builtin := parser.BuiltinTypeIdentity(name)
		if builtin == "ParcelableHolder" && (!parcelableField || ref.IsArray || len(ref.TypeArgs) != 0) {
			errs = append(errs, fmt.Errorf("%s: builtin ParcelableHolder is unsupported by CLI generation", owner))
			return
		}
		if builtin != "" {
			if ref.Binding == nil || builtin != name {
				ref.Binding = &parser.TypeBinding{Canonical: builtin}
			}
			return
		}
		if ref.Binding != nil {
			definition := definitions[name]
			if definition == nil {
				errs = append(errs, fmt.Errorf("%s: unavailable type %q; provide its definition or regenerate from AIDL", owner, name))
				return
			}
			if ref.Binding.Package == "" {
				ref.Binding = definition
			}
			return
		}
		var candidates []string
		if definitions[name] != nil && strings.Contains(name, ".") {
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
		ref.Binding = definitions[candidates[0]]
	}
	keys := make([]string, 0, len(specs))
	for key := range specs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		ps := specs[key]
		for i := range ps.Interfaces {
			d := &ps.Interfaces[i]
			for j := range d.Methods {
				m := &d.Methods[j]
				owner := ps.AIDLPackage + "." + d.Name + "." + m.Name
				visit(owner+" return", &m.ReturnType, false)
				for k := range m.Params {
					visit(owner+" parameter "+m.Params[k].Name, &m.Params[k].Type, false)
				}
			}
		}
		for i := range ps.Parcelables {
			d := &ps.Parcelables[i]
			for j := range d.Fields {
				visit(ps.AIDLPackage+"."+d.Name+"."+d.Fields[j].Name, &d.Fields[j].Type, true)
			}
		}
		for i := range ps.Unions {
			d := &ps.Unions[i]
			for j := range d.Fields {
				visit(ps.AIDLPackage+"."+d.Name+"."+d.Fields[j].Name, &d.Fields[j].Type, false)
			}
		}
	}
	return errors.Join(errs...)
}

// typeArgRef selects a generic argument without discarding its identity.
//
// Example: Map<K,V> selects V at index 1.
func typeArgRef(refs []*spec.TypeRef, index int) *spec.TypeRef {
	if len(refs) == 0 || refs[0] == nil || index >= len(refs[0].TypeArgs) {
		return nil
	}
	return &refs[0].TypeArgs[index]
}

// arrayElementRef follows List's element while retaining array element identity.
//
// Example: List<Item> selects Item; Item[] retains Item.
func arrayElementRef(refs ...*spec.TypeRef) *spec.TypeRef {
	if len(refs) == 0 || refs[0] == nil {
		return nil
	}
	ref := refs[0]
	name := ref.Name
	if ref.Binding != nil {
		name = ref.Binding.Canonical
	}
	if !ref.IsArray && (name == "List" || name == "java.util.List") {
		return typeArgRef(refs, 0)
	}
	return ref
}

func resolveTypeKey(
	typeStr string,
	ifaceImportPath string,
	refs ...*spec.TypeRef,
) string {
	if len(refs) > 0 && refs[0] != nil && refs[0].Binding != nil {
		binding := refs[0].Binding
		if binding.Unresolved || binding.Package == "" || binding.Type == "" {
			return ""
		}
		var name strings.Builder
		for _, part := range strings.Split(binding.Type, ".") {
			name.WriteString(codegen.AIDLToGoName(part))
		}
		pkg := codegen.AIDLToGoPackage(binding.Package)
		if imported := cliParamPackages[refs[0]]; imported != "" {
			return imported + ":" + name.String()
		}
		return modulePath + "/" + pkg + ":" + name.String()
	}
	bare := typeStr
	for strings.HasPrefix(bare, "*") || strings.HasPrefix(bare, "[]") {
		if strings.HasPrefix(bare, "*") {
			bare = bare[1:]
		} else {
			bare = bare[2:]
		}
	}

	// If qualified (pkg.Type), we can't easily resolve without a full
	// import map. For spec-based generation, types are typically unqualified.
	if strings.Contains(bare, ".") {
		// binder.IBinder is special-cased elsewhere.
		return bare
	}
	if key, ok := typeByShortName[bare]; ok {
		return key
	}
	return ifaceImportPath + ":" + bare
}

// classifyType determines how a parameter type should be handled.
func classifyType(
	typeStr string,
	iface *interfaceInfo,
	refs ...*spec.TypeRef,
) typeKind {
	if _, ok := primitiveTypes[typeStr]; ok {
		return kindPrimitive
	}

	if strings.HasPrefix(typeStr, "*") {
		inner := typeStr[1:]
		if _, ok := primitiveTypes[inner]; ok {
			return kindNullablePrimitive
		}
		innerKind := classifyType(inner, iface, refs...)
		switch innerKind {
		case kindUnsupported:
			return kindUnsupported
		case kindInterfaceType, kindInterface:
			// Go interfaces are inherently nilable — strip the pointer.
			return innerKind
		default:
			return kindNullable
		}
	}

	switch typeStr {
	case "[]byte", "[]string":
		return kindPrimitiveArray
	}
	if strings.HasPrefix(typeStr, "[]") {
		elem := typeStr[2:]
		if _, ok := primitiveArrayElemTypes[elem]; ok {
			return kindPrimitiveArray
		}
	}

	if typeStr == "binder.IBinder" {
		return kindBinderIBinder
	}

	if typeStr == "any" || typeStr == legacyInterfaceType {
		return kindInterface
	}

	if strings.HasPrefix(typeStr, "map[") {
		return kindMap
	}

	if strings.HasPrefix(typeStr, "[]") {
		// Propagate unsupported element types so the method is skipped
		// instead of generating broken array serialization code.
		elemKind := classifyType(typeStr[2:], iface, arrayElementRef(refs...))
		if elemKind == kindUnsupported {
			return kindUnsupported
		}
		return kindComplexArray
	}

	// Resolve type using import context.
	key := resolveTypeKey(typeStr, iface.ImportPath, refs...)
	if key == "" {
		return kindUnsupported
	}
	if knownEnums[key] {
		return kindEnum
	}
	if knownStructs[key] != nil {
		return kindStruct
	}

	// AIDL interface type — check by Go type existence or by naming
	// convention (I+uppercase). Also verify the proxy constructor
	// exists to avoid generating references to undefined symbols.
	if knownInterfaceGoTypes[key] {
		if strings.Contains(key, ":") {
			parts := strings.SplitN(key, ":", 2)
			typeName := parts[1]
			proxyBase := typeName
			if len(typeName) >= 2 && typeName[0] == 'I' && typeName[1] >= 'A' && typeName[1] <= 'Z' {
				proxyBase = typeName[1:]
			}
			constructorKey := strings.TrimSuffix(parts[0], "/types") + ":New" + proxyBase + "Proxy"
			if knownGoProxyConstructors[constructorKey] {
				return kindInterfaceType
			}
		} else {
			return kindInterfaceType
		}
	}
	bareName := typeStr
	if strings.Contains(typeStr, ".") {
		parts := strings.SplitN(typeStr, ".", 2)
		bareName = parts[1]
	}
	if isAIDLInterfaceName(bareName) {
		// Verify the proxy constructor actually exists in Go source
		// before classifying as an interface type. Otherwise the
		// generated code will reference undefined constructors.
		proxyBase := bareName
		if len(bareName) >= 2 && bareName[0] == 'I' && bareName[1] >= 'A' && bareName[1] <= 'Z' {
			proxyBase = bareName[1:]
		}
		constructorName := "New" + proxyBase + "Proxy"
		constructorKey := key
		if strings.Contains(constructorKey, ":") {
			parts := strings.SplitN(constructorKey, ":", 2)
			constructorKey = strings.TrimSuffix(parts[0], "/types") + ":" + constructorName
		} else {
			constructorKey = iface.ImportPath + ":" + constructorName
		}
		if knownGoProxyConstructors[constructorKey] {
			return kindInterfaceType
		}
		// Proxy constructor not found; treat as unsupported to
		// avoid referencing undefined symbols in generated code.
		return kindUnsupported
	}

	// Truly unknown type — skip the method to avoid generating broken
	// JSON-based `any` code for types we cannot resolve.
	return kindUnsupported
}

// isAIDLInterfaceName returns true if the name follows the AIDL
// interface naming convention: starts with I followed by an uppercase
// letter (e.g., "IFoo", "IActivityManager").
func isAIDLInterfaceName(
	name string,
) bool {
	if len(name) < 2 {
		return false
	}
	return name[0] == 'I' && name[1] >= 'A' && name[1] <= 'Z'
}

// allParamsSupported reports whether a method can be registered as a command.
//
// Example: a local unsupported command does not need a proxy argument codec.
func allParamsSupported(
	m methodInfo,
	iface *interfaceInfo,
) bool {
	if m.BitmapInput == bitmapCommandUnsupported {
		return true // Registration requires no Go argument conversion for this command.
	}
	methodKey := iface.ImportPath + ":" + m.Name
	hasInterfaceParamsInGo := goProxyMethodsWithInterfaceParams[methodKey]

	// Skip methods whose Go proxy uses any/legacy-interface params
	// since spec2cli cannot generate the type conversion for those.
	if hasInterfaceParamsInGo {
		return false
	}

	// Filter out identity and out params to get the effective spec
	// params (same as what the command generation will use).
	var effectiveParams []paramInfo
	for _, p := range m.Params {
		if _, isIdentity := identityParamNames[p.Name]; !isIdentity && !p.IsOut {
			effectiveParams = append(effectiveParams, p)
		}
	}

	// Check if the Go proxy method exists with matching param count.
	signature := proxyParamImports[iface.ImportPath+":"+iface.ProxyType+":"+m.Name]
	goParamTypes := signature.Types

	for _, p := range effectiveParams {
		kind := classifyType(p.Type, iface, p.Ref)
		switch kind {
		case kindUnsupported:
			return false
		case kindInterface:
			// The spec type couldn't be resolved. If the Go proxy
			// also uses any for this param, we can handle it with
			// JSON (but we already excluded those above).
			// Otherwise the generated code will have a type mismatch.
			return false
		}
	}

	// Cross-validate spec-resolved types against Go proxy's actual
	// param types. Skip methods where types don't match (wrong
	// package resolution). We compare the Go proxy's actual param
	// types against what spec2cli would resolve them to.
	if len(goParamTypes) == len(effectiveParams) {
		for i, p := range effectiveParams {
			goType := goParamTypes[i]
			goBase := typeBaseName(goType)
			goTypePkg := typePkgAlias(goType)

			// Primitives always match.
			if _, ok := primitiveTypes[goBase]; ok {
				continue
			}
			if goBase == "IBinder" || goBase == "error" {
				continue
			}

			ref := p.Ref
			if strings.HasPrefix(p.Type, "[]") {
				ref = arrayElementRef(ref)
			}
			specKey := resolveTypeKey(p.Type, iface.ImportPath, ref)
			if !strings.Contains(specKey, ":") {
				continue
			}
			parts := strings.SplitN(specKey, ":", 2)
			specBase := typeBaseName(parts[1])

			// If Go proxy's type base name doesn't match the
			// spec-resolved type base name, the resolution is wrong.
			if goBase != specBase {
				return false
			}

			// An import alias is not a package identity (e.g. contentTypes).
			if goTypePkg != "" && signature.Imports[goTypePkg] != parts[0] {
				return false
			}
		}
	}

	return true
}

// typeBaseName extracts the bare type name from a Go type string,
// stripping package qualifiers, slices, and pointers.
// e.g., "face.Feature" -> "Feature", "[]common.AudioUuid" -> "AudioUuid",
// "[]*pkg.T" -> "T".
// Uses a loop to strip ALL leading [] and * prefixes, not just one.
func typeBaseName(
	t string,
) string {
loop:
	for {
		switch {
		case strings.HasPrefix(t, "[]"):
			t = t[2:]
		case strings.HasPrefix(t, "*"):
			t = t[1:]
		default:
			break loop
		}
	}
	if idx := strings.LastIndex(t, "."); idx >= 0 {
		t = t[idx+1:]
	}
	return t
}

// hasNumericVersionSuffix returns true if the string ends with a
// version-like numeric suffix (e.g., "v2", "v3"). These directory
// names typically don't match the Go package name declared inside.
func hasNumericVersionSuffix(s string) bool {
	if len(s) < 2 {
		return false
	}
	last := s[len(s)-1]
	if last < '0' || last > '9' {
		return false
	}
	// Walk backwards past all trailing digits.
	i := len(s) - 1
	for i >= 0 && s[i] >= '0' && s[i] <= '9' {
		i--
	}
	// Check if the character before the digits is 'v' (as in "v2", "v3").
	return i >= 0 && s[i] == 'v'
}

// typePkgAlias extracts the package alias from a Go type string.
// e.g., "face.Feature" -> "face", "Feature" -> "", "[]common.AudioUuid" -> "common".
func typePkgAlias(
	t string,
) string {
	t = strings.TrimPrefix(t, "[]")
	t = strings.TrimPrefix(t, "*")
	if idx := strings.Index(t, "."); idx >= 0 {
		return t[:idx]
	}
	return ""
}

// classifyFieldType classifies a struct field's type using the struct's
// own import context.
func classifyFieldType(
	typeStr string,
	si *structInfo,
	refs ...*spec.TypeRef,
) typeKind {
	if _, ok := primitiveTypes[typeStr]; ok {
		return kindPrimitive
	}

	if strings.HasPrefix(typeStr, "*") {
		inner := typeStr[1:]
		if _, ok := primitiveTypes[inner]; ok {
			return kindNullablePrimitive
		}
		innerKind := classifyFieldType(inner, si, refs...)
		switch innerKind {
		case kindInterfaceType, kindInterface:
			// Go interfaces are inherently nilable — strip the pointer.
			return innerKind
		default:
			return kindNullable
		}
	}

	switch typeStr {
	case "[]byte", "[]string":
		return kindPrimitiveArray
	}
	if strings.HasPrefix(typeStr, "[]") {
		elem := typeStr[2:]
		if _, ok := primitiveArrayElemTypes[elem]; ok {
			return kindPrimitiveArray
		}
	}

	if typeStr == "binder.IBinder" {
		return kindBinderIBinder
	}
	if typeStr == "any" || typeStr == legacyInterfaceType {
		return kindInterface
	}
	if strings.HasPrefix(typeStr, "map[") {
		return kindMap
	}
	if strings.HasPrefix(typeStr, "[]") {
		// Propagate unsupported element types so the field is skipped
		// instead of generating broken array serialization code.
		elemKind := classifyFieldType(typeStr[2:], si, arrayElementRef(refs...))
		if elemKind == kindUnsupported {
			return kindUnsupported
		}
		return kindComplexArray
	}

	key := resolveTypeKey(typeStr, si.ImportPath, refs...)
	if key == "" {
		return kindUnsupported
	}
	if knownEnums[key] {
		return kindEnum
	}
	if knownStructs[key] != nil {
		return kindStruct
	}

	if knownInterfaceGoTypes[key] {
		return kindInterfaceType
	}

	// Unknown field type: fall back to JSON serialization.
	return kindInterface
}

// ---- Import alias resolution for generated code ----

// genContext holds the state needed during code generation for resolving
// type names into the correct import alias in the generated file.
type genContext struct {
	iface         *interfaceInfo
	ifaceAlias    string            // import alias for the interface's package
	importAliases map[string]string // importPath -> alias in generated code
	aliasCounts   map[string]int    // for generating unique aliases
}

// resolveGoType converts a type string into a fully-qualified Go type
// expression using the import aliases in the generated code.
func (gc *genContext) resolveGoType(
	typeStr string,
	refs ...*spec.TypeRef,
) string {
	if strings.HasPrefix(typeStr, "*") {
		return "*" + gc.resolveGoType(typeStr[1:], refs...)
	}
	if strings.HasPrefix(typeStr, "[]") {
		return "[]" + gc.resolveGoType(typeStr[2:], arrayElementRef(refs...))
	}
	if strings.HasPrefix(typeStr, "map[") {
		depth := 0
		keyEnd := 0
		for i, ch := range typeStr {
			switch ch {
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					keyEnd = i
				}
			}
			if keyEnd > 0 {
				break
			}
		}
		keyType := typeStr[4:keyEnd]
		valType := typeStr[keyEnd+1:]
		return "map[" + gc.resolveGoType(keyType, typeArgRef(refs, 0)) + "]" + gc.resolveGoType(valType, typeArgRef(refs, 1))
	}

	if _, ok := primitiveTypes[typeStr]; ok {
		return typeStr
	}
	switch typeStr {
	case "any", legacyInterfaceType:
		return "any"
	case "error":
		return typeStr
	}

	if len(refs) > 0 && refs[0] != nil && refs[0].Binding != nil && refs[0].Binding.Type != "" {
		key := resolveTypeKey(typeStr, gc.iface.ImportPath, refs...)
		parts := strings.SplitN(key, ":", 2)
		return gc.ensureImport(parts[0]) + "." + parts[1]
	}
	// Qualified type "pkg.Type".
	if strings.Contains(typeStr, ".") {
		parts := strings.SplitN(typeStr, ".", 2)
		pkgAlias := parts[0]
		typeName := parts[1]

		// "binder.IBinder" is a well-known import.
		if pkgAlias == "binder" {
			return typeStr
		}

		// For other qualified types, we can't easily resolve without
		// a full import map. Return as-is.
		_ = typeName
		return typeStr
	}

	// Check if the type is in a different package via cross-package lookup.
	key := resolveTypeKey(typeStr, gc.iface.ImportPath, refs...)
	if strings.Contains(key, ":") {
		parts := strings.SplitN(key, ":", 2)
		importPath := parts[0]
		typeName := parts[1]
		if importPath != gc.iface.ImportPath {
			alias := gc.ensureImport(importPath)
			return alias + "." + typeName
		}
	}

	// Unqualified type in the same package as the interface.
	return gc.ifaceAlias + "." + typeStr
}

// resolveFieldGoType resolves a struct field's type to a Go expression
// using the struct's own import context.
func (gc *genContext) resolveFieldGoType(
	typeStr string,
	parentSI *structInfo,
	refs ...*spec.TypeRef,
) string {
	if strings.HasPrefix(typeStr, "*") {
		return "*" + gc.resolveFieldGoType(typeStr[1:], parentSI, refs...)
	}
	if strings.HasPrefix(typeStr, "[]") {
		return "[]" + gc.resolveFieldGoType(typeStr[2:], parentSI, arrayElementRef(refs...))
	}
	if strings.HasPrefix(typeStr, "map[") {
		depth := 0
		keyEnd := 0
		for i, ch := range typeStr {
			switch ch {
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					keyEnd = i
				}
			}
			if keyEnd > 0 {
				break
			}
		}
		keyType := typeStr[4:keyEnd]
		valType := typeStr[keyEnd+1:]
		return "map[" + gc.resolveFieldGoType(keyType, parentSI, typeArgRef(refs, 0)) + "]" + gc.resolveFieldGoType(valType, parentSI, typeArgRef(refs, 1))
	}

	if _, ok := primitiveTypes[typeStr]; ok {
		return typeStr
	}
	switch typeStr {
	case "any", legacyInterfaceType:
		return "any"
	case "error":
		return typeStr
	}

	if len(refs) > 0 && refs[0] != nil && refs[0].Binding != nil && refs[0].Binding.Type != "" {
		key := resolveTypeKey(typeStr, parentSI.ImportPath, refs...)
		parts := strings.SplitN(key, ":", 2)
		return gc.ensureImport(parts[0]) + "." + parts[1]
	}
	if strings.Contains(typeStr, ".") {
		parts := strings.SplitN(typeStr, ".", 2)
		pkgAlias := parts[0]
		if pkgAlias == "binder" {
			return typeStr
		}
		return typeStr
	}

	// Check if the type is in a different package via cross-package lookup.
	key := resolveTypeKey(typeStr, parentSI.ImportPath, refs...)
	if strings.Contains(key, ":") {
		parts := strings.SplitN(key, ":", 2)
		importPath := parts[0]
		typeName := parts[1]
		if importPath != parentSI.ImportPath {
			alias := gc.ensureImport(importPath)
			return alias + "." + typeName
		}
	}

	// Unqualified: type is in the struct's own package.
	if parentSI.ImportPath == modulePath {
		return typeStr
	}
	alias := gc.ensureImport(parentSI.ImportPath)
	return alias + "." + typeStr
}

// ensureImport makes sure an import path has an alias in the generated
// code and returns that alias.
func (gc *genContext) ensureImport(
	importPath string,
) string {
	if importPath == "github.com/AndroidGoLab/binder/binder" {
		return "binder"
	}
	if alias, ok := gc.importAliases[importPath]; ok {
		return alias
	}
	pkgName := filepath.Base(importPath)
	alias := uniqueAlias(pkgName, gc.aliasCounts)
	gc.importAliases[importPath] = alias
	return alias
}

// ---- Needs tracking for imports ----

type needsTracker struct {
	hex     bool
	json    bool
	strconv bool
	strings bool
}

// ---- Generation: registry_gen.go ----

func writeRegistryGen(
	outDir string,
	interfaces []*interfaceInfo,
) error {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by spec2cli. DO NOT EDIT.\n\n")
	buf.WriteString("package main\n\n")
	buf.WriteString("func init() {\n")
	buf.WriteString("\tgeneratedRegistry = &Registry{\n")
	buf.WriteString("\t\tServices: map[string]*ServiceInfo{\n")

	for _, iface := range interfaces {
		fmt.Fprintf(&buf, "\t\t\t%q: {\n", iface.Descriptor)
		fmt.Fprintf(&buf, "\t\t\t\tDescriptor: %q,\n", iface.Descriptor)
		buf.WriteString("\t\t\t\tMethods: []MethodInfo{\n")
		for _, m := range iface.Methods {
			fmt.Fprintf(&buf, "\t\t\t\t\t{Name: %q", m.Name)
			if len(m.Params) > 0 {
				buf.WriteString(", Params: []ParamInfo{")
				for i, p := range m.Params {
					if i > 0 {
						buf.WriteString(", ")
					}
					fmt.Fprintf(&buf, "{Name: %q, Type: %q}", p.Name, normalizeType(p.Type))
				}
				buf.WriteString("}")
			}
			if m.ReturnType != "" {
				fmt.Fprintf(&buf, ", ReturnType: %q", normalizeType(m.ReturnType))
			}
			buf.WriteString("},\n")
		}
		buf.WriteString("\t\t\t\t},\n")
		buf.WriteString("\t\t\t},\n")
	}

	buf.WriteString("\t\t},\n")
	buf.WriteString("\t}\n")
	buf.WriteString("}\n")

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("formatting registry_gen.go: %w\n\nsource:\n%s", err, buf.String())
	}

	return writeGeneratedCLI(filepath.Join(outDir, "registry_gen.go"), formatted)
}

// ---- Generation: gen/<aidl_pkg>/commands.go (one package per AIDL package) ----

const (
	// connImportPath is the import path of the connection management
	// package that generated subpackages import.
	connImportPath = modulePath + "/cmd/bindercli/conn"

	// outputImportPath is the import path of the output formatting
	// package that generated subpackages import.
	outputImportPath = modulePath + "/cmd/bindercli/output"

	// discoveryImportPath is the import path of the service discovery
	// package that generated subpackages import.
	discoveryImportPath = modulePath + "/cmd/bindercli/discovery"
)

type commandableIface struct {
	iface          *interfaceInfo
	importAlias    string
	commandMethods []methodInfo
}

// genPackageInfo holds metadata about a generated subpackage.
type genPackageInfo struct {
	// GoPackageName is the Go package name (e.g., "android_app").
	GoPackageName string

	// ImportPath is the full import path under gen/.
	ImportPath string

	// RelDir is the directory path relative to outputDir
	// (e.g., "gen/android_app").
	RelDir string
}

// aidlPkgToGoPkg converts an AIDL package prefix to a Go package name.
// e.g., "android.app" -> "android_app",
//
//	"com.android.internal_.app" -> "com_android_internal__app",
//	"aaudio" -> "aaudio".
func aidlPkgToGoPkg(
	aidlPkg string,
) string {
	return strings.NewReplacer(
		".", "_",
	).Replace(aidlPkg)
}

// aidlPackageOf extracts the AIDL package from a descriptor.
// e.g., "android.app.IActivityManager" -> "android.app",
//
//	"aaudio.IAAudioService" -> "aaudio".
func aidlPackageOf(
	descriptor string,
) string {
	idx := strings.LastIndex(descriptor, ".")
	if idx < 0 {
		return descriptor
	}
	return descriptor[:idx]
}

// writeCommandsGenPackages generates one Go package per AIDL package
// under outputDir/gen/<aidl_pkg>/commands.go. Each package exports a
// Register(root *cobra.Command) function. Returns metadata about all
// generated packages for the register_gen.go import list.
func writeCommandsGenPackages(
	outDir string,
	interfaces []*interfaceInfo,
) ([]genPackageInfo, error) {
	if err := cleanupGeneratedCommands(outDir); err != nil {
		return nil, err
	}

	// Group commandable interfaces by AIDL package.
	type pkgGroup struct {
		commandables []commandableIface
	}
	groups := map[string]*pkgGroup{}

	for _, iface := range interfaces {
		if iface.ImportPath == modulePath {
			continue
		}

		constructorKey := iface.ImportPath + ":" + iface.ProxyConstructor
		if !knownGoProxyConstructors[constructorKey] {
			continue
		}

		var cmdMethods []methodInfo
		for _, m := range iface.Methods {
			if !allParamsSupported(m, iface) {
				continue
			}
			cmdMethods = append(cmdMethods, m)
		}
		if len(cmdMethods) == 0 {
			continue
		}

		aidlPkg := aidlPackageOf(iface.Descriptor)
		g, ok := groups[aidlPkg]
		if !ok {
			g = &pkgGroup{}
			groups[aidlPkg] = g
		}
		g.commandables = append(g.commandables, commandableIface{
			iface:          iface,
			commandMethods: cmdMethods,
		})
	}

	// Also generate the knownServiceNames init in a separate
	// register_gen.go (handled by writeRegisterGen), so we write
	// the knownServiceNames map init there.

	// Sort AIDL packages for deterministic output.
	aidlPkgs := make([]string, 0, len(groups))
	for pkg := range groups {
		aidlPkgs = append(aidlPkgs, pkg)
	}
	sort.Strings(aidlPkgs)

	var genPkgs []genPackageInfo

	for _, aidlPkg := range aidlPkgs {
		g := groups[aidlPkg]
		goPkgName := aidlPkgToGoPkg(aidlPkg)
		relDir := filepath.Join("gen", goPkgName)
		pkgDir := filepath.Join(outDir, relDir)

		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			return nil, fmt.Errorf("creating %s: %w", pkgDir, err)
		}

		if err := writeGenPackage(pkgDir, goPkgName, g.commandables); err != nil {
			return nil, fmt.Errorf("writing %s: %w", pkgDir, err)
		}

		genPkgs = append(genPkgs, genPackageInfo{
			GoPackageName: goPkgName,
			ImportPath:    modulePath + "/cmd/bindercli/" + relDir,
			RelDir:        relDir,
		})
	}

	fmt.Fprintf(os.Stderr, "Generated %d subpackages under gen/\n", len(genPkgs))
	return genPkgs, nil
}

// cleanupGeneratedCommands removes only marked CLI outputs, preserving neighbors.
//
// Example: a handwritten file beside an obsolete commands.go remains untouched.
func cleanupGeneratedCommands(outDir string) error {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != "commands_gen.go" && (!strings.HasPrefix(name, "commands_gen_") || !strings.HasSuffix(name, ".go")) {
			continue
		}
		if err := removeGeneratedCLI(filepath.Join(outDir, name)); err != nil {
			return err
		}
	}
	return cleanupGeneratedCLIDir(filepath.Join(outDir, "gen"))
}

// cleanupGeneratedCLIDir removes owned commands and prunes empty directories.
//
// Example: a handwritten neighbor keeps its containing directory intact.
func cleanupGeneratedCLIDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if err := cleanupGeneratedCLIDir(path); err != nil {
				return err
			}
			continue
		}
		if filepath.Ext(path) != ".go" {
			continue
		}
		if err := removeGeneratedCLI(path); err != nil {
			return err
		}
	}
	entries, err = os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return os.Remove(dir)
	}
	return nil
}

// removeGeneratedCLI removes an existing file only if the CLI generator owns it.
//
// Example: a handwritten file is retained during stale-output cleanup.
func removeGeneratedCLI(path string) error {
	producer, err := codegen.ReadGeneratedProducer(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if producer != codegen.ProducerCLI {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// writeGeneratedCLI refuses to overwrite a handwritten destination.
//
// Example: a conflicting commands.go causes generation to fail.
func writeGeneratedCLI(
	path string,
	data []byte,
) error {
	producer, err := codegen.ReadGeneratedProducer(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && producer != codegen.ProducerCLI {
		return fmt.Errorf("refusing to overwrite handwritten file %s", path)
	}
	return os.WriteFile(path, data, 0o644)
}

// writeGenPackage writes a single commands.go file for one AIDL package
// group. The file defines a Register(root *cobra.Command) function that
// adds all interface commands for that AIDL package.
//
// Example: a group with only an unsupported command needs no service imports.
func writeGenPackage(
	pkgDir string,
	goPkgName string,
	commandables []commandableIface,
) error {
	// Each subpackage gets its own independent alias namespace.
	importAliases := map[string]string{}
	aliasCounts := map[string]int{
		"context":   1,
		"errors":    1,
		"fmt":       1,
		"os":        1,
		"cobra":     1,
		"binder":    1,
		"conn":      1,
		"output":    1,
		"discovery": 1,
		"hex":       1,
		"json":      1,
		"strconv":   1,
		"strings":   1,
	}

	// Reserve the package name itself to avoid alias collisions.
	aliasCounts[goPkgName] = 1

	// Assign import aliases for each interface's package.
	for i := range commandables {
		ci := &commandables[i]
		alias, ok := importAliases[ci.iface.ImportPath]
		if !ok {
			alias = uniqueAlias(ci.iface.PkgName, aliasCounts)
			importAliases[ci.iface.ImportPath] = alias
		}
		ci.importAlias = alias
	}

	// Generate the body first to determine which imports are used.
	var body bytes.Buffer

	// Write the Register function.
	body.WriteString("// Register adds all generated commands for this AIDL package to root.\n")
	body.WriteString("func Register(root *cobra.Command) {\n")
	for _, ci := range commandables {
		fmt.Fprintf(&body, "\troot.AddCommand(%s())\n", cmdGroupFuncName(ci.iface))
	}
	body.WriteString("}\n\n")

	// Write each interface group and its method commands.
	for _, ci := range commandables {
		gc := &genContext{
			iface:         ci.iface,
			ifaceAlias:    ci.importAlias,
			importAliases: importAliases,
			aliasCounts:   aliasCounts,
		}
		writeInterfaceGroup(&body, ci, gc)
	}

	// Determine which imports the body actually uses.
	bodyStripped := stripStringLiterals(body.String())

	fileImportAliases := map[string]string{}
	for importPath, alias := range importAliases {
		if bodyUsesAlias(bodyStripped, alias) {
			fileImportAliases[importPath] = alias
		}
	}

	needs := scanBodyNeeds(bodyStripped)

	// Assemble the full file.
	var buf bytes.Buffer
	buf.WriteString("// Code generated by spec2cli. DO NOT EDIT.\n\n")
	buf.WriteString("//go:build linux\n\n")
	fmt.Fprintf(&buf, "package %s\n\n", goPkgName)

	writeSubpackageImports(&buf, fileImportAliases, needs, bodyStripped)
	buf.Write(body.Bytes())

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("formatting commands.go: %w\n\nsource:\n%s", err, buf.String())
	}

	return writeGeneratedCLI(filepath.Join(pkgDir, "commands.go"), formatted)
}

// writeSubpackageImports writes the import block for a gen subpackage.
//
// Example: import errors only where the emitted command joins cleanup failures.
func writeSubpackageImports(
	buf *bytes.Buffer,
	importAliases map[string]string,
	needs needsTracker,
	bodyStr string,
) {
	buf.WriteString("import (\n")

	// Standard library imports.
	if bodyUsesAlias(bodyStr, "context") {
		buf.WriteString("\t\"context\"\n")
	}
	if needs.hex {
		buf.WriteString("\t\"encoding/hex\"\n")
	}
	if needs.json {
		buf.WriteString("\t\"encoding/json\"\n")
	}
	if bodyUsesAlias(bodyStr, "errors") {
		buf.WriteString("\t\"errors\"\n")
	}
	if bodyUsesAlias(bodyStr, "fmt") {
		buf.WriteString("\t\"fmt\"\n")
	}
	if bodyUsesAlias(bodyStr, "os") {
		buf.WriteString("\t\"os\"\n")
	}
	if needs.strconv {
		buf.WriteString("\t\"strconv\"\n")
	}
	if needs.strings {
		buf.WriteString("\t\"strings\"\n")
	}
	buf.WriteString("\n")

	// Well-known project imports.
	if bodyUsesAlias(bodyStr, "cobra") {
		buf.WriteString("\t\"github.com/spf13/cobra\"\n")
	}
	if bodyUsesAlias(bodyStr, "binder") {
		buf.WriteString("\t\"github.com/AndroidGoLab/binder/binder\"\n")
	}
	if bodyUsesAlias(bodyStr, "conn") {
		fmt.Fprintf(buf, "\t%q\n", connImportPath)
	}
	if bodyUsesAlias(bodyStr, "discovery") {
		fmt.Fprintf(buf, "\t%q\n", discoveryImportPath)
	}
	if bodyUsesAlias(bodyStr, "output") {
		fmt.Fprintf(buf, "\t%q\n", outputImportPath)
	}

	type importEntry struct {
		path  string
		alias string
	}
	var imports []importEntry
	for path, alias := range importAliases {
		if path == "github.com/AndroidGoLab/binder/binder" || path == modulePath {
			continue
		}
		imports = append(imports, importEntry{path: path, alias: alias})
	}
	sort.Slice(imports, func(i, j int) bool {
		return imports[i].path < imports[j].path
	})

	if len(imports) > 0 {
		buf.WriteString("\n")
	}
	for _, imp := range imports {
		pkgBase := filepath.Base(imp.path)
		needsAlias := imp.alias != pkgBase ||
			strings.HasSuffix(pkgBase, "_") ||
			hasNumericVersionSuffix(pkgBase)
		if needsAlias {
			fmt.Fprintf(buf, "\t%s %q\n", imp.alias, imp.path)
		} else {
			fmt.Fprintf(buf, "\t%q\n", imp.path)
		}
	}
	buf.WriteString(")\n\n")
}

// writeRegisterGen writes register_gen.go in the bindercli package
// that imports all gen subpackages and calls their Register functions.
// It also initializes the discovery.KnownServiceNames map.
func writeRegisterGen(
	outDir string,
	genPkgs []genPackageInfo,
) error {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by spec2cli. DO NOT EDIT.\n\n")
	buf.WriteString("//go:build linux\n\n")
	buf.WriteString("package main\n\n")

	buf.WriteString("import (\n")
	buf.WriteString("\t\"github.com/spf13/cobra\"\n\n")
	fmt.Fprintf(&buf, "\t%q\n", discoveryImportPath)
	for _, pkg := range genPkgs {
		fmt.Fprintf(&buf, "\t%s %q\n", pkg.GoPackageName, pkg.ImportPath)
	}
	buf.WriteString(")\n\n")

	// Write init that populates knownServiceNames.
	buf.WriteString("func init() {\n")
	buf.WriteString("\tdiscovery.KnownServiceNames = map[string]string{\n")
	keys := make([]string, 0, len(knownServiceNames))
	for k := range knownServiceNames {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&buf, "\t\t%q: %q,\n", k, knownServiceNames[k])
	}
	buf.WriteString("\t}\n")
	buf.WriteString("}\n\n")

	// Write addGeneratedCommands calling each package's Register.
	buf.WriteString("func addGeneratedCommands(root *cobra.Command) {\n")
	for _, pkg := range genPkgs {
		fmt.Fprintf(&buf, "\t%s.Register(root)\n", pkg.GoPackageName)
	}
	buf.WriteString("}\n")

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("formatting register_gen.go: %w\n\nsource:\n%s", err, buf.String())
	}

	return writeGeneratedCLI(filepath.Join(outDir, "register_gen.go"), formatted)
}

// stripStringLiterals removes the contents of Go string literals
// from source text, replacing them with empty strings. This prevents
// false positive import matches against descriptor strings and flag
// descriptions inside quoted text.
func stripStringLiterals(src string) string {
	var buf strings.Builder
	buf.Grow(len(src))
	i := 0
	for i < len(src) {
		switch src[i] {
		case '"':
			buf.WriteByte('"')
			i++
			for i < len(src) && src[i] != '"' {
				if src[i] == '\\' && i+1 < len(src) {
					i += 2
					continue
				}
				i++
			}
			if i < len(src) {
				buf.WriteByte('"')
				i++
			}
		case '`':
			buf.WriteByte('`')
			i++
			for i < len(src) && src[i] != '`' {
				i++
			}
			if i < len(src) {
				buf.WriteByte('`')
				i++
			}
		default:
			buf.WriteByte(src[i])
			i++
		}
	}
	return buf.String()
}

// bodyUsesAlias checks whether the generated body text (with string
// literals already stripped) references the given import alias as a
// Go qualifier (alias.ExportedIdent).
func bodyUsesAlias(
	bodyStr string,
	alias string,
) bool {
	needle := alias + "."
	idx := 0
	for {
		pos := strings.Index(bodyStr[idx:], needle)
		if pos < 0 {
			return false
		}
		absPos := idx + pos
		afterDot := absPos + len(needle)

		// The char before the alias must not be an identifier char.
		if absPos > 0 && isIdentChar(bodyStr[absPos-1]) {
			idx = afterDot
			continue
		}

		// The char after "alias." must be an uppercase letter
		// (exported Go identifier).
		if afterDot < len(bodyStr) && bodyStr[afterDot] >= 'A' && bodyStr[afterDot] <= 'Z' {
			return true
		}

		idx = afterDot
	}
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_'
}

// scanBodyNeeds determines which standard library imports are used by
// scanning the generated body text for their characteristic patterns.
func scanBodyNeeds(bodyStr string) needsTracker {
	var needs needsTracker
	needs.hex = bodyUsesAlias(bodyStr, "hex")
	needs.json = bodyUsesAlias(bodyStr, "json")
	needs.strconv = bodyUsesAlias(bodyStr, "strconv")
	needs.strings = bodyUsesAlias(bodyStr, "strings")
	return needs
}

func writeInterfaceGroup(
	buf *bytes.Buffer,
	ci commandableIface,
	gc *genContext,
) {
	iface := ci.iface
	groupFunc := cmdGroupFuncName(iface)

	fmt.Fprintf(buf, "func %s() *cobra.Command {\n", groupFunc)
	fmt.Fprintf(buf, "\tcmd := &cobra.Command{\n")
	fmt.Fprintf(buf, "\t\tUse:   %q,\n", iface.Descriptor)
	fmt.Fprintf(buf, "\t\tShort: %q,\n", iface.Descriptor+" methods")
	fmt.Fprintf(buf, "\t}\n\n")

	for _, m := range ci.commandMethods {
		fmt.Fprintf(buf, "\tcmd.AddCommand(%s())\n", cmdMethodFuncName(iface, m))
	}

	buf.WriteString("\n\treturn cmd\n}\n\n")

	for _, m := range ci.commandMethods {
		writeMethodCmd(buf, iface, ci.importAlias, m, gc)
	}
}

// writeMethodCmd emits one Binder method command with its argument and admission rules.
//
// Example: a nullable-only Bitmap command accepts an explicit null marker before opening Binder.
func writeMethodCmd(
	buf *bytes.Buffer,
	iface *interfaceInfo,
	alias string,
	m methodInfo,
	gc *genContext,
) {
	funcName := cmdMethodFuncName(iface, m)
	kebabName := camelToKebab(m.Name)
	handlerName := "run" + strings.TrimPrefix(funcName, "new")
	var shortDesc string
	switch m.BitmapInput {
	case bitmapCommandExplicitNull:
		shortDesc = "Report an absent assist screenshot (only explicit null is supported)"
		fmt.Fprintf(buf, "// %s registers the typed-null assist screenshot command.\n//\n", funcName)
		fmt.Fprintf(buf, "// Example: use %s --screenshot-null to report an absent screenshot.\n", kebabName)
	case bitmapCommandUnsupported:
		shortDesc = "Unsupported: this command requires a Bitmap body"
		fmt.Fprintf(buf, "// %s registers a command that rejects an unencodable Bitmap locally.\n//\n", funcName)
		fmt.Fprintf(buf, "// Example: use %s --help to inspect the unsupported operation without Binder.\n", kebabName)
	case bitmapCommandDefault:
		shortDesc = buildShortDesc(m)
	}

	fmt.Fprintf(buf, "func %s() *cobra.Command {\n", funcName)

	buf.WriteString("\tcmd := &cobra.Command{\n")
	fmt.Fprintf(buf, "\t\tUse:   %q,\n", kebabName)
	fmt.Fprintf(buf, "\t\tShort: %q,\n", shortDesc)

	if m.BitmapInput == bitmapCommandDefault {
		buf.WriteString("\t\tRunE: func(cmd *cobra.Command, args []string) error {\n")
		writeMethodRun(buf, iface, alias, m, gc)
		buf.WriteString("\t\t},\n")
	} else {
		fmt.Fprintf(buf, "\t\tRunE: %s,\n", handlerName)
	}
	buf.WriteString("\t}\n\n")

	if m.BitmapInput != bitmapCommandUnsupported {
		if iface.Descriptor == codegen.NativeScannerDescriptor {
			buf.WriteString("\tcmd.Flags().String(\"service-name\", \"\", \"ServiceManager name of wificond (default wifinl80211)\")\n")
			buf.WriteString("\tcmd.Flags().String(\"interface\", \"\", \"Existing wificond client interface; required when more than one exists\")\n")
		} else {
			buf.WriteString("\tcmd.Flags().String(\"service-name\", \"\", \"ServiceManager name to use instead of descriptor discovery\")\n")
		}

		for _, p := range m.Params {
			if p.IsOut {
				if p.takesOutLength() {
					fmt.Fprintf(buf, "\tcmd.Flags().Int32(%q, 0, %q)\n", outArrayLengthFlag(p), "number of "+p.Name+" elements to request (out array)")
				}
				continue
			}
			writeParamFlag(buf, p, gc)
		}
	}

	buf.WriteString("\n\treturn cmd\n")
	buf.WriteString("}\n\n")
	if m.BitmapInput != bitmapCommandDefault {
		writeBitmapCommandHandler(buf, iface, alias, m, gc, handlerName)
	}
}

// writeBitmapCommandHandler emits the named Cobra handler for a scoped Bitmap command.
//
// Example: Player returns a typed error without resolving a service or constructing a Bitmap.
func writeBitmapCommandHandler(
	buf *bytes.Buffer,
	iface *interfaceInfo,
	alias string,
	m methodInfo,
	gc *genContext,
	handlerName string,
) {
	parcelAlias := gc.ensureImport(modulePath + "/parcel")
	if m.BitmapInput == bitmapCommandUnsupported {
		fmt.Fprintf(buf, "// %s rejects the unsupported Bitmap call without opening Binder.\n//\n", handlerName)
		buf.WriteString("// Example: set-icon fails locally even when no Binder endpoint is configured.\n")
		fmt.Fprintf(buf, "func %s(\n\t_ *cobra.Command,\n\t_ []string,\n) error {\n", handlerName)
		fmt.Fprintf(buf, "\treturn fmt.Errorf(%q, %s.ErrIncompleteCodec)\n}\n\n",
			iface.Descriptor+"."+m.Name+" requires a Bitmap body: %w", parcelAlias)
		return
	}

	fmt.Fprintf(buf, "// %s sends only an explicitly absent screenshot and releases its connection.\n//\n", handlerName)
	buf.WriteString("// Example: omit --screenshot-null to reject the call before opening Binder.\n")
	fmt.Fprintf(buf, "func %s(\n\tcmd *cobra.Command,\n\t_ []string,\n) (_err error) {\n", handlerName)
	for _, p := range m.Params {
		if !p.BitmapNullFlag {
			continue
		}
		flag := p.Name + "-null"
		fmt.Fprintf(buf, "\t{\n\t\texplicitNull, err := cmd.Flags().GetBool(%q)\n", flag)
		fmt.Fprintf(buf, "\t\tif err != nil { return fmt.Errorf(%q, err) }\n", "reading flag "+flag+": %w")
		fmt.Fprintf(buf, "\t\tif !explicitNull { return fmt.Errorf(%q, %s.ErrIncompleteCodec) }\n\t}\n", "--"+flag+" is required: %w", parcelAlias)
	}
	writeMethodRun(buf, iface, alias, m, gc)
	buf.WriteString("}\n\n")
}

// writeMethodRun emits service discovery, invocation and formatting for a supported command.
//
// Example: an assist screenshot request validates its flags before obtaining a connection.
func writeMethodRun(
	buf *bytes.Buffer,
	iface *interfaceInfo,
	alias string,
	m methodInfo,
	gc *genContext,
) {
	explicitNull := m.BitmapInput == bitmapCommandExplicitNull
	if explicitNull {
		buf.WriteString("\n\t\t\tserviceName, err := cmd.Flags().GetString(\"service-name\")\n")
		buf.WriteString("\t\t\tif err != nil { return fmt.Errorf(\"reading flag service-name: %w\", err) }\n")
		buf.WriteString("\t\t\tmode, err := cmd.Root().PersistentFlags().GetString(\"format\")\n")
		buf.WriteString("\t\t\tif err != nil { return fmt.Errorf(\"reading flag format: %w\", err) }\n\n")
	}
	buf.WriteString("\t\t\tctx := cmd.Context()\n\n")
	buf.WriteString("\t\t\tconn, err := conn.Open(ctx, cmd)\n")
	buf.WriteString("\t\t\tif err != nil {\n")
	buf.WriteString("\t\t\t\treturn err\n")
	buf.WriteString("\t\t\t}\n")
	if explicitNull {
		buf.WriteString("\t\t\t// Close the connection and retain any cleanup error alongside a call error.\n")
		buf.WriteString("\t\t\t//\n\t\t\t// Example: a failed close does not replace a failed callback.\n")
		buf.WriteString("\t\t\tdefer func() {\n")
		buf.WriteString("\t\t\t\tif err := conn.Close(ctx); err != nil {\n")
		buf.WriteString("\t\t\t\t\t_err = errors.Join(_err, fmt.Errorf(\"closing Binder connection: %w\", err))\n")
		buf.WriteString("\t\t\t\t}\n\t\t\t}()\n\n")
	} else {
		buf.WriteString("\t\t\tdefer conn.Close(ctx)\n\n")
		buf.WriteString("\t\t\tserviceName, _ := cmd.Flags().GetString(\"service-name\")\n")
	}
	buf.WriteString("\t\t\tvar svc binder.IBinder\n")
	if iface.Descriptor == codegen.NativeScannerDescriptor {
		buf.WriteString("\t\t\tinterfaceName, _ := cmd.Flags().GetString(\"interface\")\n")
		buf.WriteString("\t\t\tsvc, err = discovery.FindWifiScanner(ctx, conn, serviceName, interfaceName)\n")
	} else {
		buf.WriteString("\t\t\tif serviceName != \"\" {\n")
		buf.WriteString("\t\t\t\tsvc, err = conn.GetService(ctx, serviceName)\n")
		buf.WriteString("\t\t\t} else {\n")
		fmt.Fprintf(buf, "\t\t\t\tsvc, err = discovery.FindServiceByDescriptor(ctx, conn, %q)\n", iface.Descriptor)
		buf.WriteString("\t\t\t}\n")
	}
	buf.WriteString("\t\t\tif err != nil {\n")
	buf.WriteString("\t\t\t\treturn err\n")
	buf.WriteString("\t\t\t}\n\n")

	fmt.Fprintf(buf, "\t\t\tsvcProxy := %s.%s(svc)\n\n", alias, iface.ProxyConstructor)

	for _, p := range m.Params {
		if p.IsOut {
			// Out params carry no input value. An out array sends its length as
			// the requested element count, sized by a --<name>-length flag.
			if p.takesOutLength() {
				fmt.Fprintf(buf, "\t\t\t%sLen, _ := cmd.Flags().GetInt32(%q)\n", paramVarName(p), outArrayLengthFlag(p))
			}
			continue
		}
		writeParamExtraction(buf, p, gc)
	}

	// Out and inout values come back as results after the return value.
	var lhs []string
	if m.ReturnType != "" {
		lhs = append(lhs, "result")
	}
	for _, p := range m.Params {
		switch {
		case p.IsOut:
			fmt.Fprintf(buf, "\t\t\tvar %s %s\n", paramVarName(p), gc.resolveGoType(p.Type, p.Ref))
			lhs = append(lhs, paramVarName(p))
		case p.IsDestination:
			lhs = append(lhs, paramVarName(p))
		}
	}
	// result is the only variable not declared above, so it decides := or =.
	assign := "="
	if m.ReturnType != "" {
		assign = ":="
	}
	lhs = append(lhs, "err")
	fmt.Fprintf(buf, "\t\t\t%s %s svcProxy.%s(ctx", strings.Join(lhs, ", "), assign, m.Name)
	for _, p := range m.Params {
		switch {
		case p.takesOutLength():
			fmt.Fprintf(buf, ", int(%sLen)", paramVarName(p))
		case p.IsOut:
		default:
			fmt.Fprintf(buf, ", %s", paramVarName(p))
		}
	}
	buf.WriteString(")\n")
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(%q, err)\n", iface.Descriptor+"."+m.Name+": %w")
	buf.WriteString("\t\t\t}\n\n")

	if !explicitNull {
		buf.WriteString("\t\t\tmode, _ := cmd.Root().PersistentFlags().GetString(\"format\")\n")
	}
	buf.WriteString("\t\t\tf := output.NewFormatter(mode, cmd.OutOrStdout())\n")
	var destinations []paramInfo
	for _, p := range m.Params {
		if p.IsDestination {
			destinations = append(destinations, p)
		}
	}
	switch {
	case m.DisplayModePresence:
		buf.WriteString("\t\t\tf.Value(\"present\", result != nil)\n")
	case m.BitmapPresence:
		buf.WriteString("\t\t\tf.Value(\"present\", !result.IsNull())\n")
	case len(destinations) > 0:
		// Out and inout values are part of the reply; print them with the result.
		buf.WriteString("\t\t\tf.Result(map[string]any{\n")
		if m.ReturnType != "" {
			buf.WriteString("\t\t\t\t\"result\": result,\n")
		} else {
			buf.WriteString("\t\t\t\t\"status\": \"ok\",\n")
		}
		for _, p := range destinations {
			fmt.Fprintf(buf, "\t\t\t\t%q: %s,\n", p.Name, paramVarName(p))
		}
		buf.WriteString("\t\t\t})\n")
	case m.ReturnType != "":
		buf.WriteString("\t\t\tf.Value(\"result\", result)\n")
	default:
		buf.WriteString("\t\t\tf.Value(\"status\", \"ok\")\n")
	}

	buf.WriteString("\t\t\treturn nil\n")
}

// ---- Per-param flag registration ----

// writeParamFlag emits the cobra flag registration for one method
// parameter by parameter kind, and marks every non-optional, non-nullable
// parameter's flag required; the per-field flags emitted for a known
// struct parameter are not marked required.
//
// Example: an int32 parameter `id` emits
// `cmd.Flags().Int32("id", 0, "id (int32)")` and
// `_ = cmd.MarkFlagRequired("id")`.
func writeParamFlag(
	buf *bytes.Buffer,
	p paramInfo,
	gc *genContext,
) {
	if p.BitmapNullFlag {
		fmt.Fprintf(buf, "\tcmd.Flags().Bool(%q, false, %q)\n", p.Name+"-null", "Explicitly send a null "+p.Name+"; present Bitmap values are unsupported")
		return
	}
	if p.RequiredScannerSettings {
		flagName := camelToKebab(p.Name)
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (required JSON object; byte arrays are base64)")
		// TODO: this and the other emitted `_ = cmd.MarkFlagRequired(...)`
		// lines blanket-ignore an error only a programming mistake can
		// cause; emit an assertion (panic on error) instead.
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)
		return
	}
	if isOptionalDisplayModeCLI(p.Ref) {
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", p.Name, p.Name+" (optional JSON object; omit to clear)")
		return
	}
	if strings.HasPrefix(p.Type, "*") && isIncompleteCLIScalar(p.Ref) {
		return
	}
	kind := classifyType(p.Type, gc.iface, p.Ref)
	flagName := p.Name

	switch kind {
	case kindPrimitive:
		fi := primitiveTypes[p.Type]
		fmt.Fprintf(buf, "\tcmd.Flags().%s(%q, %s, %q)\n",
			fi.FlagMethod, flagName, fi.ZeroVal, p.Name+" ("+p.Type+")")
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)

	case kindPrimitiveArray:
		desc := p.Name
		switch p.Type {
		case "[]byte":
			desc += " (hex bytes)"
		case "[]string":
			desc += " (comma-separated)"
		default:
			desc += " (comma-separated " + p.Type[2:] + ")"
		}
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, desc)
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)

	case kindStruct:
		key := resolveTypeKey(p.Type, gc.iface.ImportPath, p.Ref)
		si := knownStructs[key]
		if si != nil {
			writeStructFlags(buf, flagName, si, gc, 0)
		} else {
			fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (JSON)")
			fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)
		}

	case kindEnum:
		fmt.Fprintf(buf, "\tcmd.Flags().Int32(%q, 0, %q)\n", flagName, p.Name+" ("+p.Type+" enum)")
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)

	case kindBinderIBinder:
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (service name)")
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)

	case kindInterface:
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (JSON)")
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)

	case kindInterfaceType:
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (service name for "+p.Type+")")
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)

	case kindNullable:
		inner := p.Type[1:]
		innerKind := classifyType(inner, gc.iface, p.Ref)
		switch innerKind {
		case kindStruct:
			key := resolveTypeKey(inner, gc.iface.ImportPath, p.Ref)
			si := knownStructs[key]
			if si != nil {
				writeStructFlags(buf, flagName, si, gc, 0)
			} else {
				fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (JSON, optional)")
			}
		default:
			fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (optional, JSON)")
		}

	case kindNullablePrimitive:
		inner := p.Type[1:]
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (optional "+inner+")")

	case kindMap, kindComplexArray:
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, p.Name+" (JSON "+normalizeType(p.Type)+")")
		fmt.Fprintf(buf, "\t_ = cmd.MarkFlagRequired(%q)\n", flagName)
	}
}

func writeStructFlags(
	buf *bytes.Buffer,
	prefix string,
	si *structInfo,
	gc *genContext,
	depth int,
) {
	if depth > 3 {
		fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", prefix, prefix+" (JSON)")
		return
	}

	for _, f := range si.Fields {
		flagName := prefix + "-" + camelToKebab(f.Name)
		fKind := classifyFieldType(f.Type, si, f.Ref)

		switch fKind {
		case kindPrimitive:
			fi := primitiveTypes[f.Type]
			fmt.Fprintf(buf, "\tcmd.Flags().%s(%q, %s, %q)\n",
				fi.FlagMethod, flagName, fi.ZeroVal, prefix+"."+f.Name+" ("+f.Type+")")

		case kindPrimitiveArray:
			desc := prefix + "." + f.Name
			switch f.Type {
			case "[]byte":
				desc += " (hex bytes)"
			case "[]string":
				desc += " (comma-separated)"
			default:
				desc += " (comma-separated " + f.Type[2:] + ")"
			}
			fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, desc)

		case kindEnum:
			fmt.Fprintf(buf, "\tcmd.Flags().Int32(%q, 0, %q)\n", flagName, prefix+"."+f.Name+" (enum)")

		case kindStruct:
			key := resolveTypeKey(f.Type, si.ImportPath, f.Ref)
			innerSI := knownStructs[key]
			if innerSI != nil && depth < 3 {
				writeStructFlags(buf, flagName, innerSI, gc, depth+1)
			} else {
				fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, flagName+" (JSON)")
			}

		default:
			fmt.Fprintf(buf, "\tcmd.Flags().String(%q, \"\", %q)\n", flagName, prefix+"."+f.Name+" (JSON)")
		}
	}
}

// ---- Per-param value extraction ----

func writeParamExtraction(
	buf *bytes.Buffer,
	p paramInfo,
	gc *genContext,
) {
	if p.BitmapNullFlag {
		name := paramVarName(p)
		typ := gc.resolveGoType(p.Type, p.Ref)
		fmt.Fprintf(buf, "\t\t\t%s := %sNullBitmap()\n", name, typ[:strings.LastIndexByte(typ, '.')+1])
		return
	}
	if p.RequiredScannerSettings {
		varName := paramVarName(p)
		flagName := camelToKebab(p.Name)
		writeJSONExtraction(buf, p.Type, flagName, varName, gc, p.Ref)
		fmt.Fprintf(buf, "\t\t\tif %s == nil { return fmt.Errorf(%q) }\n\n", varName, "--"+flagName+" requires a JSON object")
		return
	}
	if isOptionalDisplayModeCLI(p.Ref) {
		writeJSONExtraction(buf, p.Type, p.Name, paramVarName(p), gc, p.Ref)
		return
	}
	kind := classifyType(p.Type, gc.iface, p.Ref)
	flagName := p.Name
	varName := paramVarName(p)

	switch kind {
	case kindPrimitive:
		fi := primitiveTypes[p.Type]
		fmt.Fprintf(buf, "\t\t\t%s, err := cmd.Flags().%s(%q)\n", varName, fi.GetMethod, flagName)
		buf.WriteString("\t\t\tif err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
		buf.WriteString("\t\t\t}\n\n")

	case kindPrimitiveArray:
		writePrimitiveArrayExtraction(buf, p.Type, flagName, varName)

	case kindStruct:
		writeStructExtraction(buf, p.Type, flagName, varName, gc, 0, p.Ref)

	case kindEnum:
		writeEnumExtraction(buf, p.Type, flagName, varName, gc, p.Ref)

	case kindBinderIBinder:
		writeBinderExtraction(buf, flagName, varName)

	case kindInterface:
		writeInterfaceExtraction(buf, flagName, varName)

	case kindInterfaceType:
		writeInterfaceTypeExtraction(buf, p.Type, flagName, varName, gc, p.Ref)

	case kindNullable:
		writeNullableExtraction(buf, p.Type, flagName, varName, gc, p.Ref)

	case kindNullablePrimitive:
		writeNullablePrimitiveExtraction(buf, p.Type, flagName, varName)

	case kindMap, kindComplexArray:
		writeJSONExtraction(buf, p.Type, flagName, varName, gc, p.Ref)

	}
}

func writePrimitiveArrayExtraction(
	buf *bytes.Buffer,
	typeStr string,
	flagName string,
	varName string,
) {
	switch typeStr {
	case "[]byte":
		fmt.Fprintf(buf, "\t\t\t%sHex, err := cmd.Flags().GetString(%q)\n", varName, flagName)
		buf.WriteString("\t\t\tif err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
		buf.WriteString("\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\t%s, err := hex.DecodeString(%sHex)\n", varName, varName)
		buf.WriteString("\t\t\tif err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"invalid hex for %s: %%w\", err)\n", flagName)
		buf.WriteString("\t\t\t}\n\n")

	case "[]string":
		fmt.Fprintf(buf, "\t\t\t%sStr, err := cmd.Flags().GetString(%q)\n", varName, flagName)
		buf.WriteString("\t\t\tif err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
		buf.WriteString("\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\tvar %s []string\n", varName)
		fmt.Fprintf(buf, "\t\t\tif %sStr != \"\" {\n", varName)
		fmt.Fprintf(buf, "\t\t\t\t%s = strings.Split(%sStr, \",\")\n", varName, varName)
		buf.WriteString("\t\t\t}\n\n")

	default:
		elemType := typeStr[2:]
		parseFunc, bitSize := elemParseInfo(elemType)

		fmt.Fprintf(buf, "\t\t\t%sStr, err := cmd.Flags().GetString(%q)\n", varName, flagName)
		buf.WriteString("\t\t\tif err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
		buf.WriteString("\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\tvar %s %s\n", varName, typeStr)
		fmt.Fprintf(buf, "\t\t\tif %sStr != \"\" {\n", varName)
		fmt.Fprintf(buf, "\t\t\t\tfor _, _s := range strings.Split(%sStr, \",\") {\n", varName)

		switch elemType {
		case "bool":
			buf.WriteString("\t\t\t\t\t_v, _err := strconv.ParseBool(strings.TrimSpace(_s))\n")
		case "float32", "float64":
			fmt.Fprintf(buf, "\t\t\t\t\t_v, _err := strconv.%s(strings.TrimSpace(_s), %d)\n", parseFunc, bitSize)
		default:
			fmt.Fprintf(buf, "\t\t\t\t\t_v, _err := strconv.%s(strings.TrimSpace(_s), 0, %d)\n", parseFunc, bitSize)
		}

		buf.WriteString("\t\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\t\treturn fmt.Errorf(\"invalid %s in %s: %%w\", _err)\n", elemType, flagName)
		buf.WriteString("\t\t\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\t\t\t%s = append(%s, %s(_v))\n", varName, varName, elemType)
		buf.WriteString("\t\t\t\t}\n")
		buf.WriteString("\t\t\t}\n\n")
	}
}

func elemParseInfo(
	elemType string,
) (string, int) {
	switch elemType {
	case "int32":
		return "ParseInt", 32
	case "int64":
		return "ParseInt", 64
	case "float32":
		return "ParseFloat", 32
	case "float64":
		return "ParseFloat", 64
	case "bool":
		return "ParseBool", 0
	default:
		return "ParseInt", 64
	}
}

func writeStructExtraction(
	buf *bytes.Buffer,
	typeStr string,
	prefix string,
	varName string,
	gc *genContext,
	depth int,
	refs ...*spec.TypeRef,
) {
	key := resolveTypeKey(typeStr, gc.iface.ImportPath, refs...)
	si := knownStructs[key]
	if si == nil || depth > 3 {
		writeJSONExtraction(buf, typeStr, prefix, varName, gc, refs...)
		return
	}

	qualifiedType := gc.resolveGoType(typeStr, refs...)
	fmt.Fprintf(buf, "\t\t\tvar %s %s\n", varName, qualifiedType)

	for _, f := range si.Fields {
		flagName := prefix + "-" + camelToKebab(f.Name)
		fieldAccess := varName + "." + f.Name
		writeStructFieldExtraction(buf, f, flagName, fieldAccess, si, gc, depth)
	}
	buf.WriteString("\n")
}

func writeStructFieldExtraction(
	buf *bytes.Buffer,
	f structField,
	flagName string,
	fieldAccess string,
	parentSI *structInfo,
	gc *genContext,
	depth int,
) {
	fKind := classifyFieldType(f.Type, parentSI, f.Ref)

	switch fKind {
	case kindPrimitive:
		fi := primitiveTypes[f.Type]
		fmt.Fprintf(buf, "\t\t\t%s, _ = cmd.Flags().%s(%q)\n", fieldAccess, fi.GetMethod, flagName)

	case kindPrimitiveArray:
		writeStructFieldPrimitiveArray(buf, f.Type, flagName, fieldAccess)

	case kindEnum:
		tmpVar := "_" + sanitizeVarName(strings.ReplaceAll(flagName, "-", "_"))
		fmt.Fprintf(buf, "\t\t\t%s, _ := cmd.Flags().GetInt32(%q)\n", tmpVar, flagName)
		qualType := gc.resolveFieldGoType(f.Type, parentSI, f.Ref)
		fmt.Fprintf(buf, "\t\t\t%s = %s(%s)\n", fieldAccess, qualType, tmpVar)

	case kindStruct:
		key := resolveTypeKey(f.Type, parentSI.ImportPath, f.Ref)
		innerSI := knownStructs[key]
		if innerSI != nil && depth < 3 {
			for _, innerF := range innerSI.Fields {
				innerFlagName := flagName + "-" + camelToKebab(innerF.Name)
				innerFieldAccess := fieldAccess + "." + innerF.Name
				writeStructFieldExtraction(buf, innerF, innerFlagName, innerFieldAccess, innerSI, gc, depth+1)
			}
		} else {
			writeStructFieldJSON(buf, flagName, fieldAccess)
		}

	default:
		writeStructFieldJSON(buf, flagName, fieldAccess)
	}
}

func writeStructFieldPrimitiveArray(
	buf *bytes.Buffer,
	typeStr string,
	flagName string,
	fieldAccess string,
) {
	tmpVar := "_" + sanitizeVarName(strings.ReplaceAll(flagName, "-", "_"))

	switch typeStr {
	case "[]byte":
		fmt.Fprintf(buf, "\t\t\tif %s, _ := cmd.Flags().GetString(%q); %s != \"\" {\n", tmpVar, flagName, tmpVar)
		fmt.Fprintf(buf, "\t\t\t\t_decoded, _err := hex.DecodeString(%s)\n", tmpVar)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid hex for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\t\t%s = _decoded\n", fieldAccess)
		buf.WriteString("\t\t\t}\n")

	case "[]string":
		fmt.Fprintf(buf, "\t\t\tif %s, _ := cmd.Flags().GetString(%q); %s != \"\" {\n", tmpVar, flagName, tmpVar)
		fmt.Fprintf(buf, "\t\t\t\t%s = strings.Split(%s, \",\")\n", fieldAccess, tmpVar)
		buf.WriteString("\t\t\t}\n")

	default:
		elemType := typeStr[2:]
		parseFunc, bitSize := elemParseInfo(elemType)

		fmt.Fprintf(buf, "\t\t\tif %s, _ := cmd.Flags().GetString(%q); %s != \"\" {\n", tmpVar, flagName, tmpVar)
		fmt.Fprintf(buf, "\t\t\t\tfor _, _s := range strings.Split(%s, \",\") {\n", tmpVar)

		switch elemType {
		case "bool":
			buf.WriteString("\t\t\t\t\t_v, _err := strconv.ParseBool(strings.TrimSpace(_s))\n")
		case "float32", "float64":
			fmt.Fprintf(buf, "\t\t\t\t\t_v, _err := strconv.%s(strings.TrimSpace(_s), %d)\n", parseFunc, bitSize)
		default:
			fmt.Fprintf(buf, "\t\t\t\t\t_v, _err := strconv.%s(strings.TrimSpace(_s), 0, %d)\n", parseFunc, bitSize)
		}

		buf.WriteString("\t\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\t\treturn fmt.Errorf(\"invalid %s in %s: %%w\", _err)\n", elemType, flagName)
		buf.WriteString("\t\t\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\t\t\t%s = append(%s, %s(_v))\n", fieldAccess, fieldAccess, elemType)
		buf.WriteString("\t\t\t\t}\n")
		buf.WriteString("\t\t\t}\n")
	}
}

func writeStructFieldJSON(
	buf *bytes.Buffer,
	flagName string,
	fieldAccess string,
) {
	tmpVar := "_" + sanitizeVarName(strings.ReplaceAll(flagName, "-", "_"))
	fmt.Fprintf(buf, "\t\t\tif %s, _ := cmd.Flags().GetString(%q); %s != \"\" {\n", tmpVar, flagName, tmpVar)
	fmt.Fprintf(buf, "\t\t\t\tif _err := json.Unmarshal([]byte(%s), &%s); _err != nil {\n", tmpVar, fieldAccess)
	fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid JSON for %s: %%w\", _err)\n", flagName)
	buf.WriteString("\t\t\t\t}\n")
	buf.WriteString("\t\t\t}\n")
}

func writeEnumExtraction(
	buf *bytes.Buffer,
	typeStr string,
	flagName string,
	varName string,
	gc *genContext,
	refs ...*spec.TypeRef,
) {
	tmpVar := varName + "Raw"
	fmt.Fprintf(buf, "\t\t\t%s, err := cmd.Flags().GetInt32(%q)\n", tmpVar, flagName)
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
	buf.WriteString("\t\t\t}\n")

	qualType := gc.resolveGoType(typeStr, refs...)
	fmt.Fprintf(buf, "\t\t\t%s := %s(%s)\n\n", varName, qualType, tmpVar)
}

func writeBinderExtraction(
	buf *bytes.Buffer,
	flagName string,
	varName string,
) {
	fmt.Fprintf(buf, "\t\t\t%sName, err := cmd.Flags().GetString(%q)\n", varName, flagName)
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
	buf.WriteString("\t\t\t}\n")
	fmt.Fprintf(buf, "\t\t\t%s, err := conn.GetService(ctx, %sName)\n", varName, varName)
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"resolving binder %%q: %%w\", %sName, err)\n", varName)
	buf.WriteString("\t\t\t}\n\n")
}

func writeInterfaceExtraction(
	buf *bytes.Buffer,
	flagName string,
	varName string,
) {
	fmt.Fprintf(buf, "\t\t\t%sJSON, err := cmd.Flags().GetString(%q)\n", varName, flagName)
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
	buf.WriteString("\t\t\t}\n")
	fmt.Fprintf(buf, "\t\t\tvar %s any\n", varName)
	fmt.Fprintf(buf, "\t\t\tif %sJSON != \"\" {\n", varName)
	fmt.Fprintf(buf, "\t\t\t\tif err := json.Unmarshal([]byte(%sJSON), &%s); err != nil {\n", varName, varName)
	fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid JSON for %s: %%w\", err)\n", flagName)
	buf.WriteString("\t\t\t\t}\n")
	buf.WriteString("\t\t\t}\n\n")
}

func writeInterfaceTypeExtraction(
	buf *bytes.Buffer,
	typeStr string,
	flagName string,
	varName string,
	gc *genContext,
	refs ...*spec.TypeRef,
) {
	// Nullable interface types (*IFoo) arrive here after classifyType
	// strips the pointer (Go interfaces are inherently nilable).
	typeStr = strings.TrimPrefix(typeStr, "*")
	qualType := gc.resolveGoType(typeStr, refs...)

	bareName := typeStr
	proxyPkg := gc.ifaceAlias
	if strings.Contains(typeStr, ".") {
		parts := strings.SplitN(typeStr, ".", 2)
		bareName = parts[1]
	}

	// For cross-package interface types, the proxy constructor lives
	// in the type's package, not the calling interface's package.
	// Resolve using the cross-package lookup.
	key := resolveTypeKey(typeStr, gc.iface.ImportPath, refs...)
	if strings.Contains(key, ":") {
		parts := strings.SplitN(key, ":", 2)
		importPath := strings.TrimSuffix(parts[0], "/types")
		if importPath != gc.iface.ImportPath {
			proxyPkg = gc.ensureImport(importPath)
		}
	}

	// Strip the leading "I" prefix (AIDL convention) to form the
	// proxy constructor name. Some AIDL types lack the "I" prefix;
	// use the full name in that case.
	proxyBaseName := bareName
	if len(bareName) >= 2 && bareName[0] == 'I' && bareName[1] >= 'A' && bareName[1] <= 'Z' {
		proxyBaseName = bareName[1:]
	}
	proxyConstructor := "New" + proxyBaseName + "Proxy"

	fmt.Fprintf(buf, "\t\t\t%sName, err := cmd.Flags().GetString(%q)\n", varName, flagName)
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
	buf.WriteString("\t\t\t}\n")
	fmt.Fprintf(buf, "\t\t\t%sBinder, err := conn.GetService(ctx, %sName)\n", varName, varName)
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"resolving service %%q for %s: %%w\", %sName, err)\n", flagName, varName)
	buf.WriteString("\t\t\t}\n")
	fmt.Fprintf(buf, "\t\t\tvar %s %s = %s.%s(%sBinder)\n\n", varName, qualType, proxyPkg, proxyConstructor, varName)
}

func writeNullableExtraction(
	buf *bytes.Buffer,
	typeStr string,
	flagName string,
	varName string,
	gc *genContext,
	refs ...*spec.TypeRef,
) {
	inner := typeStr[1:]
	if len(refs) != 0 && isIncompleteCLIScalar(refs[0]) {
		fmt.Fprintf(buf, "\t\t\tvar %s *%s\n", varName, gc.resolveGoType(inner, refs...))
		return
	}
	innerKind := classifyType(inner, gc.iface, refs...)

	switch innerKind {
	case kindStruct:
		key := resolveTypeKey(inner, gc.iface.ImportPath, refs...)
		si := knownStructs[key]
		if si == nil {
			writeJSONExtraction(buf, typeStr, flagName, varName, gc, refs...)
			return
		}
		qualifiedType := gc.resolveGoType(inner, refs...)
		innerVar := varName + "Val"
		fmt.Fprintf(buf, "\t\t\tvar %s %s\n", innerVar, qualifiedType)
		for _, f := range si.Fields {
			fFlagName := flagName + "-" + camelToKebab(f.Name)
			fFieldAccess := innerVar + "." + f.Name
			writeStructFieldExtraction(buf, f, fFlagName, fFieldAccess, si, gc, 0)
		}
		fmt.Fprintf(buf, "\t\t\t%s := &%s\n\n", varName, innerVar)

	case kindEnum:
		fmt.Fprintf(buf, "\t\t\t%sStr, _ := cmd.Flags().GetString(%q)\n", varName, flagName)
		qualType := gc.resolveGoType(inner, refs...)
		fmt.Fprintf(buf, "\t\t\tvar %s *%s\n", varName, qualType)
		fmt.Fprintf(buf, "\t\t\tif %sStr != \"\" {\n", varName)
		fmt.Fprintf(buf, "\t\t\t\t_v, _err := strconv.ParseInt(%sStr, 0, 32)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid value for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
		fmt.Fprintf(buf, "\t\t\t\t_typed := %s(_v)\n", qualType)
		fmt.Fprintf(buf, "\t\t\t\t%s = &_typed\n", varName)
		buf.WriteString("\t\t\t}\n\n")

	default:
		writeJSONExtraction(buf, typeStr, flagName, varName, gc, refs...)
	}
}

func writeNullablePrimitiveExtraction(
	buf *bytes.Buffer,
	typeStr string,
	flagName string,
	varName string,
) {
	inner := typeStr[1:]

	fmt.Fprintf(buf, "\t\t\t%sStr, _ := cmd.Flags().GetString(%q)\n", varName, flagName)
	fmt.Fprintf(buf, "\t\t\tvar %s *%s\n", varName, inner)
	fmt.Fprintf(buf, "\t\t\tif %sStr != \"\" {\n", varName)

	switch inner {
	case "string":
		fmt.Fprintf(buf, "\t\t\t\t_v := %sStr\n", varName)
	case "bool":
		fmt.Fprintf(buf, "\t\t\t\t_v, _err := strconv.ParseBool(%sStr)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid bool for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
	case "int32":
		fmt.Fprintf(buf, "\t\t\t\t_v64, _err := strconv.ParseInt(%sStr, 0, 32)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid int32 for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
		buf.WriteString("\t\t\t\t_v := int32(_v64)\n")
	case "int64":
		fmt.Fprintf(buf, "\t\t\t\t_v, _err := strconv.ParseInt(%sStr, 0, 64)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid int64 for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
	case "float32":
		fmt.Fprintf(buf, "\t\t\t\t_v64, _err := strconv.ParseFloat(%sStr, 32)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid float32 for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
		buf.WriteString("\t\t\t\t_v := float32(_v64)\n")
	case "float64":
		fmt.Fprintf(buf, "\t\t\t\t_v, _err := strconv.ParseFloat(%sStr, 64)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid float64 for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
	case "byte":
		fmt.Fprintf(buf, "\t\t\t\t_v64, _err := strconv.ParseUint(%sStr, 0, 8)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid byte for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
		buf.WriteString("\t\t\t\t_v := byte(_v64)\n")
	case "uint16":
		fmt.Fprintf(buf, "\t\t\t\t_v64, _err := strconv.ParseUint(%sStr, 0, 16)\n", varName)
		buf.WriteString("\t\t\t\tif _err != nil {\n")
		fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid uint16 for %s: %%w\", _err)\n", flagName)
		buf.WriteString("\t\t\t\t}\n")
		buf.WriteString("\t\t\t\t_v := uint16(_v64)\n")
	}

	fmt.Fprintf(buf, "\t\t\t\t%s = &_v\n", varName)
	buf.WriteString("\t\t\t}\n\n")
}

// isOptionalDisplayModeCLI identifies the bound Java preference parcelable.
//
// Example: an omitted Display.Mode object clears the current display preference.
func isOptionalDisplayModeCLI(ref *spec.TypeRef) bool {
	return ref != nil && !ref.IsArray && ref.Binding != nil && ref.Binding.Canonical == "android.view.Display.Mode"
}

func writeJSONExtraction(
	buf *bytes.Buffer,
	typeStr string,
	flagName string,
	varName string,
	gc *genContext,
	refs ...*spec.TypeRef,
) {
	qualType := gc.resolveGoType(typeStr, refs...)

	fmt.Fprintf(buf, "\t\t\t%sJSON, err := cmd.Flags().GetString(%q)\n", varName, flagName)
	buf.WriteString("\t\t\tif err != nil {\n")
	fmt.Fprintf(buf, "\t\t\t\treturn fmt.Errorf(\"reading flag %s: %%w\", err)\n", flagName)
	buf.WriteString("\t\t\t}\n")
	fmt.Fprintf(buf, "\t\t\tvar %s %s\n", varName, qualType)
	fmt.Fprintf(buf, "\t\t\tif %sJSON != \"\" {\n", varName)
	fmt.Fprintf(buf, "\t\t\t\tif err := json.Unmarshal([]byte(%sJSON), &%s); err != nil {\n", varName, varName)
	fmt.Fprintf(buf, "\t\t\t\t\treturn fmt.Errorf(\"invalid JSON for %s: %%w\", err)\n", flagName)
	buf.WriteString("\t\t\t\t}\n")
	buf.WriteString("\t\t\t}\n\n")
}

// ---- Helpers ----

// outArrayLengthFlag names the flag that sizes an out array parameter.
func outArrayLengthFlag(p paramInfo) string {
	return camelToKebab(p.Name) + "-length"
}

// takesOutLength reports whether p is an AIDL out array (T[]), whose proxy
// takes the requested length as an input; an out List carries no length.
//
// Example: out int[] states takes --states-length; out List<T> does not.
func (p paramInfo) takesOutLength() bool {
	return p.IsOut && p.Ref != nil && p.Ref.IsArray
}

func paramVarName(
	p paramInfo,
) string {
	return "flag" + capitalize(sanitizeVarName(p.Name))
}

func buildShortDesc(
	m methodInfo,
) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Call %s(", m.Name)
	for i, p := range m.Params {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "%s %s", p.Name, p.Type)
	}
	sb.WriteString(")")
	if m.ReturnType != "" {
		fmt.Fprintf(&sb, " -> %s", m.ReturnType)
	}
	// Normalize legacy type spellings in the human-readable description.
	return strings.ReplaceAll(sb.String(), legacyInterfaceType, "any")
}

// normalizeType replaces legacy interface-type spellings with "any"
// in a Go type string.
func normalizeType(t string) string {
	return strings.ReplaceAll(t, legacyInterfaceType, "any")
}

func sanitizeVarName(
	name string,
) string {
	// Preserve trailing underscores used to escape Go reserved words.
	return name
}

func capitalize(
	s string,
) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func uniqueAlias(
	pkgName string,
	counts map[string]int,
) string {
	counts[pkgName]++
	if counts[pkgName] == 1 {
		return pkgName
	}
	return fmt.Sprintf("%s%d", pkgName, counts[pkgName])
}

func cmdGroupFuncName(
	iface *interfaceInfo,
) string {
	return "newCmd" + descriptorToIdent(iface.Descriptor)
}

func cmdMethodFuncName(
	iface *interfaceInfo,
	m methodInfo,
) string {
	return "newCmd" + descriptorToIdent(iface.Descriptor) + "_" + m.Name
}

func descriptorToIdent(
	descriptor string,
) string {
	parts := strings.Split(descriptor, ".")
	var sb strings.Builder
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		sb.WriteString(strings.ToUpper(p[:1]))
		sb.WriteString(p[1:])
	}
	return sb.String()
}

func camelToKebab(
	s string,
) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}
