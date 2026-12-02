package parcelspec

import (
	"fmt"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/javaparser"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

// JavaParcelWriter identifies a supported Java writer overload by arity.
//
// Example: a flagged Parcelable entrypoint and a direct body overload are distinct.
type JavaParcelWriter uint8

const (
	// JavaParcelWriterUnknown represents a different or unsupported method signature.
	//
	// Example: a helper accepting a third argument has no supported writer kind.
	JavaParcelWriterUnknown JavaParcelWriter = iota
	// JavaParcelWriterBody identifies writeToParcel(Parcel).
	//
	// Example: ActivityInfo.WindowLayout writes an inline body.
	JavaParcelWriterBody
	// JavaParcelWriterWithFlags identifies writeToParcel(Parcel,int).
	//
	// Example: the standard Parcelable writer receives flags.
	JavaParcelWriterWithFlags
)

// JavaDeclarations holds source identities independently of extracted wire layouts.
// A class without a parcel writer may still declare or inherit a relevant type.
//
// Example: Carrier.Member can inherit the writer of Token without naming Token in AIDL.
type JavaDeclarations struct {
	classes  map[string]javaClassDeclaration
	packages JavaPackageTypes
}

// javaClassDeclaration records only the lexical facts needed to bind wire edges.
//
// Example: a member class resolves its extends clause outside its own body.
type javaClassDeclaration struct {
	unit      *javaTypeResolver
	outer     string
	super     string
	writers   [3]bool
	ambiguous bool
}

// IndexDeclarations adds the named classes from a Java compilation unit.
// Finish indexing the corpus before using it concurrently for layout extraction.
//
// Example: index files without writeToParcel to retain their member declarations.
func (e *JavaExtractor) IndexDeclarations(
	javaSrc string,
	declarations *JavaDeclarations,
) {
	unit := e.parseCompilationUnit(javaSrc)
	declaration := unit.PackageDeclaration()
	if declaration == nil || declaration.QualifiedName() == nil {
		return
	}
	if declarations.classes == nil {
		declarations.classes = make(map[string]javaClassDeclaration)
		declarations.packages = make(JavaPackageTypes)
	}
	pkg := declaration.QualifiedName().GetText()
	resolver := newJavaTypeResolver(pkg, unit, declarations.packages)
	for _, decl := range unit.AllTypeDeclaration() {
		declarations.indexClass(resolver, "", decl.ClassDeclaration())
	}
}

// indexClass keeps lexical parent, immediate superclass spelling, and body ownership separate.
//
// Example: a nested class is keyed by its enclosing class plus its simple name.
func (d *JavaDeclarations) indexClass(
	unit *javaTypeResolver,
	outer string,
	class javaparser.IClassDeclarationContext,
) {
	if class == nil || class.Identifier() == nil || class.ClassBody() == nil {
		return
	}
	name := class.Identifier().GetText()
	identity := outer + "." + name
	if outer == "" {
		d.packages.Add(unit.packageName, name)
		identity = unit.packageName + "." + name
	}
	entry := javaClassDeclaration{unit: unit, outer: outer}
	if class.EXTENDS() != nil && class.TypeType() != nil {
		entry.super = class.TypeType().GetText()
	}
	for _, child := range class.ClassBody().AllClassBodyDeclaration() {
		member := child.MemberDeclaration()
		if member == nil {
			continue
		}
		if method, ok := member.MethodDeclaration().(*javaparser.MethodDeclarationContext); ok && !isStaticMethod(method) {
			if signature := javaParcelWriterSignature(method); signature != JavaParcelWriterUnknown {
				entry.writers[signature] = true
			}
		}
		d.indexClass(unit, identity, member.ClassDeclaration())
	}
	_, entry.ambiguous = d.classes[identity]
	d.classes[identity] = entry
}

// resolveType binds a type spelling in the specified class body and compilation unit.
//
// Example: a sibling's private member does not shadow a single-type import.
func (d *JavaDeclarations) resolveType(
	unit *javaTypeResolver,
	scope string,
	spelling string,
) (string, error) {
	head, suffix, dotted := strings.Cut(spelling, ".")
	var identity string
	for scope != "" {
		if candidate := scope + "." + head; d.classes[candidate].unit != nil {
			identity = candidate
			break
		}
		scope = d.classes[scope].outer
	}
	if identity == "" {
		resolved, err := unit.resolveImportedOrPackageType(head)
		switch {
		case err == nil:
			identity = resolved
		case dotted && d.classes[spelling].unit != nil:
			return spelling, nil
		default:
			return "", err
		}
	}
	if dotted {
		identity += "." + suffix
	}
	if d.classes[identity].unit == nil {
		return "", fmt.Errorf("unresolved Java declaration %s (from %s)", spelling, identity)
	}
	return identity, nil
}

// superclass returns the immediate superclass, not the class supplying the writer.
//
// Example: Leaf extends Carrier even when Carrier inherits Token.writeToParcel.
func (d *JavaDeclarations) superclass(identity string) (string, error) {
	entry := d.classes[identity]
	if entry.unit == nil || entry.ambiguous || entry.super == "" {
		return "", fmt.Errorf("no unambiguous Java superclass for %s", identity)
	}
	return d.resolveType(entry.unit, entry.outer, entry.super)
}

// writer returns the class that declares the instance parcel body.
//
// Example: a writer-free Carrier resolves to the nearest ancestor with writeToParcel.
func (d *JavaDeclarations) writer(
	identity string,
	signature JavaParcelWriter,
) (string, error) {
	if signature != JavaParcelWriterBody && signature != JavaParcelWriterWithFlags {
		return "", fmt.Errorf("unsupported Java writer signature for %s", identity)
	}
	start := identity
	for range len(d.classes) {
		entry := d.classes[identity]
		if entry.writers[signature] && !entry.ambiguous {
			return identity, nil
		}
		next, err := d.superclass(identity)
		if err != nil {
			return "", err
		}
		identity = next
	}
	return "", fmt.Errorf("cyclic Java superclass chain for %s", start)
}

// bindWireValue binds a direct instance field or a super writer call at its use site.
//
// Example: this.body resolves in its declaring class, never by its generated Go name.
func (l *parcelableListener) bindWireValue(
	field *FieldSpec,
	expr javaparser.IExpressionContext,
	signature JavaParcelWriter,
) {
	d := l.declarations
	if !l.exactWire || d == nil {
		return
	}
	name := expr.GetText()
	super := field.Type == "delegate" && name == "super"
	if !super && !l.provedJavaWriterValue(expr, false) {
		// Expression-derived values need their own attribution before they can
		// enter the direct field binding contract.
		return
	}
	owner := l.packageName + "." + l.className
	entry := d.classes[owner]
	binding := &spec.JavaWireBinding{BodyWriter: signature == JavaParcelWriterBody}
	field.Binding = binding
	var err error
	switch {
	case entry.unit == nil || entry.ambiguous:
		err = fmt.Errorf("no unambiguous Java declaration for %s", owner)
	case super:
		binding.Declaration, err = d.superclass(owner)
	default:
		binding.Declaration, err = d.resolveType(entry.unit, owner, l.declaredFieldTypes[strings.TrimPrefix(name, "this.")])
	}
	if err == nil {
		binding.Writer, err = d.writer(binding.Declaration, signature)
	}
	if err != nil {
		binding.Error = err.Error()
	}
}

// bindDeclaredCreator resolves a source-proved creator occurrence in its Java unit.
//
// Example: a SharedLibraryInfo typed list selects its own class, not an inherited writer.
func (l *parcelableListener) bindDeclaredCreator(
	name string,
	operation string,
	spelling string,
	condition string,
) *FieldSpec {
	result := &FieldSpec{Name: name, Type: operation, Condition: condition}
	if l.declarations == nil {
		return result
	}
	owner := l.packageName + "." + l.className
	entry := l.declarations.classes[owner]
	b := &spec.JavaWireBinding{}
	result.Binding = b
	if entry.unit == nil || entry.ambiguous {
		b.Error = "no unambiguous Java declaration for " + owner
		return result
	}
	var err error
	b.Declaration, err = l.declarations.resolveType(entry.unit, owner, spelling)
	if err == nil {
		b.Writer, err = l.declarations.writer(b.Declaration, JavaParcelWriterWithFlags)
	}
	if err != nil {
		b.Error = err.Error()
	}
	return result
}
