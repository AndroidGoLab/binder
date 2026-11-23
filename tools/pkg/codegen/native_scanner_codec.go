package codegen

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

const (
	// scannerPackage owns wificond's source-bound inputs.
	//
	// Example: same-named types in other packages are not scanner inputs.
	scannerPackage = "android.net.wifi.nl80211"

	// NativeScannerDescriptor identifies the interface with the required scanner inputs.
	//
	// Example: obtain this Binder from an existing wificond client.
	NativeScannerDescriptor = scannerPackage + ".IWifiScannerImpl"

	// scannerNativePath is the package directory shared by source and emitted code.
	//
	// Example: the supplied native root contains this directory with the five bodies.
	scannerNativePath = "android/net/wifi/nl80211"

	// parcelImport identifies the parcel implementation required by native codec signatures.
	//
	// Example: an alias of this package may name the *Parcel parameter.
	parcelImport = "github.com/AndroidGoLab/binder/parcel"
)

// scannerNativeTypes lists the complete body closure required by the scanner.
//
// Example: PnoSettings requires the PnoNetwork implementation as well as its own.
var scannerNativeTypes = [...]string{"SingleScanSettings", "PnoSettings", "ChannelSettings", "HiddenNetwork", "PnoNetwork"}

// scannerRequestType maps exact AIDL method names to their single settings body.
//
// Example: scanRequest (not ScanRequest) receives SingleScanSettings.
func scannerRequestType(method string) string {
	switch method {
	case "scan", "scanRequest":
		return "SingleScanSettings"
	case "startPnoScan":
		return "PnoSettings"
	default:
		return ""
	}
}

// NativeScannerInputs is the set of exact scanner positions validated against native input sources.
//
// Example: the zero value admits nothing in corpora without scanner requests.
type NativeScannerInputs struct {
	methods map[string]string
}

// Required reports whether a resolved scalar input occupies an admitted position.
//
// Example: the first parameter of scan accepts the canonical SingleScanSettings identity only.
func (s NativeScannerInputs) Required(
	descriptor string,
	method string,
	position int,
	identity string,
) bool {
	return descriptor == NativeScannerDescriptor && position == 0 && identity != "" && s.methods[method] == identity
}

// ReadNativeScannerInputs admits scanner requests only when the supplied maintained source owns every body.
//
// Example: an overlay with no PnoNetwork implementation fails before either generator emits output.
func ReadNativeScannerInputs(
	packages []*spec.PackageSpec,
	nativeRoot string,
	binderModuleRoot string,
	emittedGoRoot string,
) (NativeScannerInputs, error) {
	var inputs NativeScannerInputs
	for _, pkg := range packages {
		if pkg.AIDLPackage != scannerPackage {
			continue
		}
		for _, iface := range pkg.Interfaces {
			if iface.Name != "IWifiScannerImpl" {
				continue
			}
			for _, method := range iface.Methods {
				name := scannerRequestType(method.Name)
				if name == "" {
					continue
				}
				if iface.Descriptor != NativeScannerDescriptor || pkg.GoPackage != scannerNativePath {
					return NativeScannerInputs{}, fmt.Errorf("native scanner %s has a noncanonical interface or package", method.Name)
				}
				identity := scannerPackage + "." + name
				if !matchesScannerParameter(method.Params, name, identity) {
					return NativeScannerInputs{}, fmt.Errorf("native scanner %s requires one non-null %s input", method.Name, identity)
				}
				if inputs.methods == nil {
					inputs.methods = make(map[string]string, 3)
				}
				if _, duplicate := inputs.methods[method.Name]; duplicate {
					return NativeScannerInputs{}, fmt.Errorf("duplicate native scanner method %s", method.Name)
				}
				inputs.methods[method.Name] = identity
			}
		}
		if len(inputs.methods) == 0 {
			continue
		}
		if nativeRoot == "" {
			return NativeScannerInputs{}, fmt.Errorf("native scanner inputs require -native-impls")
		}
		if binderModuleRoot == "" {
			return NativeScannerInputs{}, fmt.Errorf("native scanner inputs require the Binder Go module")
		}
		if err := rejectScannerOutputAlias(nativeRoot, binderModuleRoot); err != nil {
			return NativeScannerInputs{}, err
		}
		if err := rejectScannerOutputAlias(nativeRoot, emittedGoRoot); err != nil {
			return NativeScannerInputs{}, err
		}
		dir, err := scannerBodyDir(nativeRoot)
		if err != nil {
			return NativeScannerInputs{}, err
		}
		for _, body := range scannerNativeTypes {
			if err := validateScannerBody(pkg, dir, body); err != nil {
				return NativeScannerInputs{}, err
			}
		}
	}
	return inputs, nil
}

// matchesScannerParameter verifies the source-binding contract for a native request.
//
// Example: a nullable, array, aliased, or out-parameter is not admitted.
func matchesScannerParameter(
	params []spec.ParamSpec,
	name string,
	identity string,
) bool {
	if len(params) != 1 || params[0].Direction != spec.DirectionIn {
		return false
	}
	ref := params[0].Type
	return !ref.IsArray && ref.FixedSize == "" && !ref.IsNullable && len(ref.TypeArgs) == 0 && ref.Binding != nil &&
		!ref.Binding.Unresolved && ref.Binding.Canonical == identity && ref.Binding.Package == scannerPackage && ref.Binding.Type == name
}

// rejectScannerOutputAlias keeps native source separate from the generator's output owner.
//
// Example: native_impls remains valid beneath -output ., but . and symlinks to it do not.
func rejectScannerOutputAlias(
	nativeRoot string,
	emittedGoRoot string,
) error {
	for _, relative := range []string{"", scannerNativePath} {
		emittedPath := filepath.Join(emittedGoRoot, relative)
		emitted, err := os.Stat(emittedPath)
		if os.IsNotExist(err) {
			continue // Output may not have been created yet.
		}
		if err == nil && !emitted.IsDir() {
			return nil // There is no emitted Go tree at this path.
		}
		if err != nil {
			return fmt.Errorf("native scanner emitted Go output %s: %w", emittedPath, err)
		}
		sourcePath := filepath.Join(nativeRoot, relative)
		source, err := os.Stat(sourcePath)
		if err != nil {
			return fmt.Errorf("native scanner source directory %s: %w", sourcePath, err)
		}
		if os.SameFile(source, emitted) {
			return fmt.Errorf("native scanner source is an emitted Go output: %s aliases %s", sourcePath, emittedPath)
		}
	}
	return nil
}

// scannerBodyDir ensures every source directory is reachable by the generator's file walk.
//
// Example: a symlinked package directory is not copied by filepath.Walk and cannot supply codecs.
func scannerBodyDir(nativeRoot string) (string, error) {
	nativeRoot = filepath.Clean(nativeRoot)
	dir := filepath.Join(nativeRoot, scannerNativePath)
	for current := dir; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return "", fmt.Errorf("native scanner source directory %s: %w", current, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("native scanner source path %s is not a directory", current)
		}
		if current == nativeRoot {
			return dir, nil
		}
	}
}

// validateScannerBody checks the declared overlay entry and canonical source file.
//
// Example: a stale generated android/.../pnonetwork.go outside nativeRoot is not a codec source.
func validateScannerBody(
	pkg *spec.PackageSpec,
	dir string,
	name string,
) error {
	declared := false
	for _, body := range pkg.Parcelables {
		if body.Name == name && body.NativeParcelable {
			declared = true
			break
		}
	}
	if !declared {
		return fmt.Errorf("native scanner body %s is not declared native", name)
	}
	path := filepath.Join(dir, AIDLToGoFileName(name))
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("native scanner body %s: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("native scanner body %s in %s is not a regular file", name, path)
	}
	file, err := goparser.ParseFile(token.NewFileSet(), path, nil, goparser.ParseComments|goparser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("native scanner body %s: %w", name, err)
	}
	for _, group := range file.Comments {
		if group.Pos() >= file.Package {
			break
		}
		for _, comment := range group.List {
			if constraint.IsGoBuild(comment.Text) || constraint.IsPlusBuild(comment.Text) {
				return fmt.Errorf("native scanner body %s must be available without build constraints", name)
			}
		}
	}
	if file.Name.Name != "nl80211" || !hasScannerBody(file, name) {
		return fmt.Errorf("native scanner body %s in %s must declare the struct, MarshalParcel, and UnmarshalParcel", name, path)
	}
	return nil
}

// hasScannerBody verifies a struct and both parcel method definitions in one native source file.
//
// Example: an empty stub declaration or a method for a different receiver does not count.
func hasScannerBody(
	file *ast.File,
	name string,
) bool {
	var parcelAlias string
	for _, imp := range file.Imports {
		if imp.Path.Value != strconv.Quote(parcelImport) && imp.Path.Value != "`"+parcelImport+"`" {
			continue
		}
		parcelAlias = "parcel"
		if imp.Name != nil {
			parcelAlias = imp.Name.Name
		}
		break
	}
	if parcelAlias == "" || parcelAlias == "." || parcelAlias == "_" {
		return false
	}
	var structured, marshal, unmarshal bool
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, item := range d.Specs {
				typ, ok := item.(*ast.TypeSpec)
				if ok && typ.Name.Name == name && !typ.Assign.IsValid() && typ.TypeParams == nil {
					_, structured = typ.Type.(*ast.StructType)
				}
			}
		case *ast.FuncDecl:
			if !matchesScannerParcelMethod(d, name, parcelAlias) {
				continue
			}
			switch d.Name.Name {
			case "MarshalParcel":
				marshal = true
			case "UnmarshalParcel":
				unmarshal = true
			}
		}
	}
	return structured && marshal && unmarshal
}

// matchesScannerParcelMethod checks the generated caller's exact native method contract.
//
// Example: UnmarshalParcel(*parcel.Parcel) error on *PnoNetwork qualifies.
func matchesScannerParcelMethod(
	decl *ast.FuncDecl,
	name string,
	parcelAlias string,
) bool {
	if decl.Body == nil || len(decl.Body.List) == 0 || decl.Recv.NumFields() != 1 ||
		decl.Type.Params.NumFields() != 1 || decl.Type.Results.NumFields() != 1 {
		return false
	}
	receiver, ok := decl.Recv.List[0].Type.(*ast.StarExpr)
	if !ok || !scannerIdent(receiver.X, name) {
		return false
	}
	param, ok := decl.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	qualified, ok := param.X.(*ast.SelectorExpr)
	return ok && scannerIdent(qualified.X, parcelAlias) && qualified.Sel.Name == "Parcel" &&
		scannerIdent(decl.Type.Results.List[0].Type, "error")
}

// scannerIdent compares an AST identifier without accepting selectors or other names.
//
// Example: a result type alias cannot substitute for the declared error return.
func scannerIdent(
	expr ast.Expr,
	name string,
) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}

// hasBody reports whether this validated inventory supplies a parcelable body.
//
// Example: a native PnoNetwork takes precedence over its uncertain Java layout.
func (s NativeScannerInputs) hasBody(
	pkg string,
	name string,
) bool {
	return pkg == scannerPackage && len(s.methods) != 0 && slices.Contains(scannerNativeTypes[:], name)
}

// scannerInputOptions binds a validated method's one input to this emission.
//
// Example: retain the settings pointer only for Scan's input, not an unrelated return.
func scannerInputOptions(
	opts GenOptions,
	method *parser.MethodDecl,
) GenOptions {
	if opts.CurrentDef != NativeScannerDescriptor || len(method.Params) != 1 {
		return opts
	}
	ts := method.Params[0].Type
	if ts != nil && !ts.IsArray && len(ts.TypeArgs) == 0 && ts.Binding != nil && !ts.Binding.Unresolved &&
		opts.NativeScannerInputs.Required(opts.CurrentDef, method.MethodName, 0, ts.Binding.Canonical) {
		opts.scannerInput = ts
	}
	return opts
}

// requiredScannerInput selects the one validated parameter in a native scanner request.
//
// Example: an unrelated interface using the same parcelable does not gain the required scanner envelope.
func requiredScannerInput(
	ts *parser.TypeSpecifier,
	opts GenOptions,
) bool {
	return ts != nil && ts == opts.scannerInput
}
