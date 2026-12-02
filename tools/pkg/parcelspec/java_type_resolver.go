package parcelspec

import (
	_ "embed"
	"fmt"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/javaparser"
)

const (
	// javaLangPackage is implicitly imported on demand by every Java unit (JLS 7.3).
	//
	// Example: an unimported "String" resolves to "java.lang.String".
	javaLangPackage = "java.lang"
)

// javaLangTypesSource lists the public top-level java.lang types, one per
// line, with "#" comment lines naming how to regenerate it from a JDK.
//
// Example: the line "CharSequence" makes java.lang.CharSequence visible.
//
//go:embed java_lang_types.txt
var javaLangTypesSource string

// javaLangTypes is the set parsed from javaLangTypesSource.
//
// Example: javaLangTypes["String"] is true.
var javaLangTypes = parseJavaLangTypes(javaLangTypesSource)

// parseJavaLangTypes reads the embedded java.lang type list.
//
// Example: "# header\nString\n" yields {"String"}.
func parseJavaLangTypes(src string) map[string]bool {
	types := map[string]bool{}
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		types[line] = true
	}
	return types
}

// JavaPackageTypes records which top-level types each Java package declares
// in the corpus, so a name can be resolved to the unit's own package or to an
// on-demand import only when that package really declares it.
//
// Example: {"android.content": {"ClipData": true}} lets Intent.java's
// unimported "ClipData" resolve to "android.content.ClipData".
type JavaPackageTypes map[string]map[string]bool

// Add records that pkg declares the top-level type simple.
//
// Example: Add("android.content", "ClipData") for android/content/ClipData.java.
func (t JavaPackageTypes) Add(pkg, simple string) {
	names := t[pkg]
	if names == nil {
		names = map[string]bool{}
		t[pkg] = names
	}
	names[simple] = true
}

// Declares reports whether pkg declares the top-level type simple; java.lang
// answers from the embedded JDK list because the corpus does not carry it.
//
// Example: Declares("java.lang", "String") is true.
func (t JavaPackageTypes) Declares(pkg, simple string) bool {
	if pkg == javaLangPackage {
		return javaLangTypes[simple]
	}
	return t[pkg][simple]
}

// javaTypeResolver resolves compilation-unit imports and package types.
// Class-body lexical scope is owned by JavaDeclarations.
//
// Example: in android/content/Intent.java, "Rect" resolves to
// "android.graphics.Rect" through its import, "ClipData" to
// "android.content.ClipData" through the package, and "String" to
// "java.lang.String".
type javaTypeResolver struct {
	packageName string
	packages    JavaPackageTypes

	// imported maps a single-type import's simple name to its qualified name.
	imported map[string]string

	// onDemand lists the packages imported on demand, java.lang first.
	onDemand []string
}

// newJavaTypeResolver indexes the declarations and imports of one unit.
//
// Example: newJavaTypeResolver("android.app", unit, packages) for AppOpsManager.java.
func newJavaTypeResolver(
	packageName string,
	unit javaparser.ICompilationUnitContext,
	packages JavaPackageTypes,
) *javaTypeResolver {
	r := &javaTypeResolver{
		packageName: packageName,
		packages:    packages,
		imported:    map[string]string{},
		onDemand:    []string{javaLangPackage},
	}
	for _, imp := range unit.AllImportDeclaration() {
		if imp.STATIC() != nil || imp.QualifiedName() == nil {
			continue
		}
		name := imp.QualifiedName().GetText()
		if imp.MUL() != nil {
			r.onDemand = append(r.onDemand, name)
			continue
		}
		r.imported[name[strings.LastIndexByte(name, '.')+1:]] = name
	}
	return r
}

// resolveImportedOrPackageType resolves a simple name after lexical members.
//
// Example: an explicit import takes precedence over an on-demand package.
func (r *javaTypeResolver) resolveImportedOrPackageType(name string) (string, error) {
	if qualified, ok := r.imported[name]; ok {
		return qualified, nil
	}
	if r.packages.Declares(r.packageName, name) {
		return r.packageName + "." + name, nil
	}
	var qualified string
	for _, pkg := range r.onDemand {
		if !r.packages.Declares(pkg, name) {
			continue
		}
		candidate := pkg + "." + name
		if qualified != "" && qualified != candidate {
			return "", fmt.Errorf("java type %q is ambiguous in a unit of package %s", name, r.packageName)
		}
		qualified = candidate
	}
	if qualified == "" {
		return "", fmt.Errorf("java type %q is not visible in a unit of package %s", name, r.packageName)
	}
	return qualified, nil
}
