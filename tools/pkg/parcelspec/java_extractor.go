package parcelspec

import (
	"strings"
	"unicode"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/AndroidGoLab/binder/tools/pkg/javaparser"
)

const (
	// javaPredictionEpochSize is the number of extraction calls served by one cache pair.
	//
	// Example: parsing file 201 begins the second epoch.
	javaPredictionEpochSize = 200
)

// JavaExtractor reuses an ANTLR lexer and parser with private prediction caches.
//
// Example: after 200 files, the next extraction starts with fresh prediction caches.
type JavaExtractor struct {
	lexer        *javaparser.JavaLexer
	stream       *antlr.CommonTokenStream
	parser       *javaparser.JavaParser
	filesInEpoch int
	// Declarations is the read-only corpus index used to bind Java wire edges.
	Declarations *JavaDeclarations
}

// NewJavaExtractor creates a reusable extractor.
func NewJavaExtractor() *JavaExtractor {
	// Initialize with empty input; will be reset per file.
	input := antlr.NewInputStream("")
	lexer := javaparser.NewJavaLexer(input)
	stream := antlr.NewCommonTokenStream(lexer, antlr.TokenDefaultChannel)
	parser := javaparser.NewJavaParser(stream)
	parser.RemoveErrorListeners()

	e := &JavaExtractor{
		lexer:  lexer,
		stream: stream,
		parser: parser,
	}
	e.resetPredictionCaches()
	return e
}

// resetPredictionCaches replaces both interpreters while retaining the grammar ATNs.
//
// Example: parser DFA states from one epoch are not consulted in the next.
func (e *JavaExtractor) resetPredictionCaches() {
	lexerATN := e.lexer.GetATN()
	parserATN := e.parser.GetATN()
	e.lexer.Interpreter = antlr.NewLexerATNSimulator(e.lexer, lexerATN, newPredictionDFAs(lexerATN), antlr.NewPredictionContextCache())
	e.parser.Interpreter = antlr.NewParserATNSimulator(e.parser, parserATN, newPredictionDFAs(parserATN), antlr.NewPredictionContextCache())
	e.filesInEpoch = 0
}

// newPredictionDFAs allocates one private DFA for each ATN decision.
//
// Example: extractors share grammar decisions but not learned transitions.
func newPredictionDFAs(atn *antlr.ATN) []*antlr.DFA {
	dfas := make([]*antlr.DFA, len(atn.DecisionToState))
	for i, state := range atn.DecisionToState {
		dfas[i] = antlr.NewDFA(state, i)
	}
	return dfas
}

// JavaLayout is an extracted layout together with source evidence of omissions.
//
// Example: an unrecognized method call makes only its own layout uncertain.
type JavaLayout struct {
	ParcelableSpec
	Notes  []string
	Writer JavaParcelWriter
}

// ExtractSpecs parses parcelable layouts using the package declared in Java.
//
// Example: a class under framework/src belongs to its declared package.
func (e *JavaExtractor) ExtractSpecs(javaSrc string) []ParcelableSpec {
	layouts := e.ExtractSpecsWithNotes(javaSrc)
	result := make([]ParcelableSpec, 0, len(layouts))
	for _, layout := range layouts {
		result = append(result, layout.ParcelableSpec)
	}
	return result
}

// ExtractSpecsWithNotes preserves diagnostics separately from projected fields.
//
// Example: a delegated write can be flagged without changing the projected YAML.
func (e *JavaExtractor) ExtractSpecsWithNotes(javaSrc string) []JavaLayout {
	if e.Declarations == nil {
		return e.ExtractSelectedSpecsWithNotes(javaSrc, nil)
	}
	return e.ExtractSelectedSpecsWithNotes(javaSrc, allJavaOwners{})
}

// JavaExactOwners selects the canonical classes eligible for exact wire extraction.
//
// Example: a verified source digest confers exact handling only on its recorded owner.
type JavaExactOwners interface {
	// IncludesJavaOwner reports whether a canonical Java class is eligible.
	//
	// Example: android.content.pm.PackageInstaller.SessionInfo identifies a nested owner.
	IncludesJavaOwner(canonical string) bool
}

// allJavaOwners enables exact treatment for all classes with indexed declarations.
//
// Example: a self-contained Java fixture can exercise its whole lexical tree.
type allJavaOwners struct{}

// IncludesJavaOwner accepts every canonical owner.
//
// Example: a child class is eligible even when nested in a nonparcelable parent.
func (allJavaOwners) IncludesJavaOwner(string) bool { return true }

// ExtractSelectedSpecsWithNotes applies exact rules only to eligible canonical owners.
//
// Example: a selected nested body and an unselected sibling share the same source file.
func (e *JavaExtractor) ExtractSelectedSpecsWithNotes(
	javaSrc string,
	exactOwners JavaExactOwners,
) []JavaLayout {
	tree := e.parseCompilationUnit(javaSrc)
	declaration := tree.PackageDeclaration()
	if declaration == nil || declaration.QualifiedName() == nil {
		return nil
	}

	listener := newParcelableListener(declaration.QualifiedName().GetText())
	listener.declarations = e.Declarations
	listener.exactOwners = exactOwners
	antlr.ParseTreeWalkerDefault.Walk(listener, tree)
	return listener.layouts
}

// parseCompilationUnit reuses the extractor's parser to parse one source unit.
//
// Example: index declarations before attempting to extract writer layouts.
func (e *JavaExtractor) parseCompilationUnit(javaSrc string) javaparser.ICompilationUnitContext {
	if e.filesInEpoch == javaPredictionEpochSize {
		e.resetPredictionCaches()
	}
	e.filesInEpoch++
	e.lexer.SetInputStream(antlr.NewInputStream(javaSrc))
	e.stream.SetTokenSource(e.lexer)
	e.parser.SetTokenStream(e.stream)
	return e.parser.CompilationUnit()
}

// ExtractSpecs is a convenience function for one-shot extraction.
//
// Example: inspect the declared layouts in one Java source file.
func ExtractSpecs(javaSrc string) []ParcelableSpec {
	return NewJavaExtractor().ExtractSpecs(javaSrc)
}

// javaWriteMethodToSpecType maps Java Parcel write method names
// to their corresponding spec type strings.
var javaWriteMethodToSpecType = map[string]string{
	"writeString8":      "string8",
	"writeString8Array": "string8_array",
	"writeString":       "string16",
	"writeString16":     "string16",
	"writeInt":          "int32",
	"writeLong":         "int64",
	"writeFloat":        "float32",
	"writeDouble":       "float64",
	"writeBoolean":      "bool",
	"writeBundle":       "bundle",
	// TODO: distinguish class-named writeParcelable framing from writeTypedObject.
	"writeParcelable":        "typed_object",
	"writeTypedObject":       "typed_object",
	"writeByte":              "int32",
	"writeByteArray":         "byte_array",
	"writeIntArray":          "int_array",
	"writeLongArray":         "long_array",
	"writeFloatArray":        "float_array",
	"writeDoubleArray":       "double_array",
	"writeBooleanArray":      "boolean_array",
	"writeStringArray":       "string_array",
	"writeBlob":              "blob",
	"writeStrongBinder":      "binder",
	"writeList":              "write_list",
	"writeTypedArray":        "typed_array",
	"writeArraySet":          "array_set",
	"writeStringList":        "string_list",
	"writePersistableBundle": "persistable_bundle",
}

// deriveFieldName converts a Java field name to a spec field name
// by stripping the leading "m" prefix convention.
// For dot-qualified names (e.g., "item.mText"), only the last segment
// is used, so the loop variable prefix is discarded.
func deriveFieldName(javaFieldName string) string {
	// Strip qualifier prefix: "item.mText" -> "mText".
	if idx := strings.LastIndexByte(javaFieldName, '.'); idx >= 0 {
		javaFieldName = javaFieldName[idx+1:]
	}

	if len(javaFieldName) < 2 {
		return javaFieldName
	}

	// Strip leading "m" prefix if followed by an uppercase letter.
	if javaFieldName[0] == 'm' && unicode.IsUpper(rune(javaFieldName[1])) {
		return javaFieldName[1:]
	}

	// Capitalize first letter.
	return string(unicode.ToUpper(rune(javaFieldName[0]))) + javaFieldName[1:]
}
