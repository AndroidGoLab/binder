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

// javaTypeResolver maps a type name as written in one Java compilation unit
// to its fully qualified name in the JLS 6.4.1 shadowing order: classes
// declared in the unit (nested ones included), single-type imports, the
// unit's own package, then on-demand imports including the implicit java.lang.
//
// Example: in android/content/Intent.java, "Rect" resolves to
// "android.graphics.Rect" through its import, "ClipData" to
// "android.content.ClipData" through the package, and "String" to
// "java.lang.String".
type javaTypeResolver struct {
	packageName string
	packages    JavaPackageTypes

	// declared maps a simple class name declared in the unit to its
	// qualified name; an empty value marks a name declared twice.
	declared map[string]string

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
		declared:    map[string]string{},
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
	for _, typeDecl := range unit.AllTypeDeclaration() {
		r.declareClass(packageName, typeDecl.ClassDeclaration())
	}
	return r
}

// declareClass records a class and, recursively, its member classes.
//
// Example: AppOpsManager declares AppOpsManager.PackageOps and AppOpsManager.OpEntry.
func (r *javaTypeResolver) declareClass(
	outer string,
	class javaparser.IClassDeclarationContext,
) {
	if class == nil || class.Identifier() == nil {
		return
	}
	simple := class.Identifier().GetText()
	qualified := outer + "." + simple
	switch existing, ok := r.declared[simple]; {
	case !ok:
		r.declared[simple] = qualified
	case existing != qualified:
		r.declared[simple] = ""
	}
	body := class.ClassBody()
	if body == nil {
		return
	}
	for _, member := range body.AllClassBodyDeclaration() {
		if m := member.MemberDeclaration(); m != nil {
			r.declareClass(qualified, m.ClassDeclaration())
		}
	}
}

// Resolve returns the qualified name of a type written as name in the unit.
// A dotted name resolves its first segment and keeps the rest.
//
// Example: "AppOpsManager.OpEntry" becomes "android.app.AppOpsManager.OpEntry".
func (r *javaTypeResolver) Resolve(name string) (string, error) {
	head, rest, dotted := strings.Cut(name, ".")
	qualified, err := r.resolveSimple(head)
	if err != nil {
		return "", err
	}
	if dotted {
		return qualified + "." + rest, nil
	}
	return qualified, nil
}

// resolveSimple resolves one undotted type name by JLS shadowing order.
//
// Example: "Rect" with "import android.graphics.Rect;" is "android.graphics.Rect".
func (r *javaTypeResolver) resolveSimple(name string) (string, error) {
	if qualified, ok := r.declared[name]; ok {
		if qualified == "" {
			return "", fmt.Errorf("java type %q is declared more than once in a unit of package %s", name, r.packageName)
		}
		return qualified, nil
	}
	if qualified, ok := r.imported[name]; ok {
		return qualified, nil
	}
	if r.packages.Declares(r.packageName, name) {
		return r.packageName + "." + name, nil
	}
	var candidates []string
	for _, pkg := range r.onDemand {
		if r.packages.Declares(pkg, name) {
			candidates = append(candidates, pkg+"."+name)
		}
	}
	switch len(candidates) {
	case 0:
		return "", fmt.Errorf("java type %q is not visible in a unit of package %s", name, r.packageName)
	case 1:
		return candidates[0], nil
	default:
		return "", fmt.Errorf("java type %q is ambiguous in a unit of package %s: %v", name, r.packageName, candidates)
	}
}
