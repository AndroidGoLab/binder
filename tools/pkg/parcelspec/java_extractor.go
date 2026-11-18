package parcelspec

import (
	"strings"
	"unicode"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/AndroidGoLab/binder/tools/pkg/javaparser"
)

// JavaExtractor reuses an ANTLR lexer/parser across multiple files.
// The DFA cache built by the ATN simulator persists across calls,
// dramatically reducing allocation and GC pressure.
type JavaExtractor struct {
	lexer  *javaparser.JavaLexer
	stream *antlr.CommonTokenStream
	parser *javaparser.JavaParser
}

// NewJavaExtractor creates a reusable extractor.
func NewJavaExtractor() *JavaExtractor {
	// Initialize with empty input; will be reset per file.
	input := antlr.NewInputStream("")
	lexer := javaparser.NewJavaLexer(input)
	stream := antlr.NewCommonTokenStream(lexer, antlr.TokenDefaultChannel)
	parser := javaparser.NewJavaParser(stream)
	parser.RemoveErrorListeners()

	return &JavaExtractor{
		lexer:  lexer,
		stream: stream,
		parser: parser,
	}
}

// JavaLayout is an extracted layout together with source evidence of omissions.
//
// Example: an unrecognized method call makes only its own layout uncertain.
type JavaLayout struct {
	ParcelableSpec
	Notes []string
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
	input := antlr.NewInputStream(javaSrc)
	e.lexer.SetInputStream(input)
	e.stream.SetTokenSource(e.lexer)
	e.parser.SetTokenStream(e.stream)

	tree := e.parser.CompilationUnit()
	declaration := tree.PackageDeclaration()
	if declaration == nil || declaration.QualifiedName() == nil {
		return nil
	}

	listener := newParcelableListener(declaration.QualifiedName().GetText())
	antlr.ParseTreeWalkerDefault.Walk(listener, tree)
	return listener.layouts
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
	"writeString8":           "string8",
	"writeString":            "string16",
	"writeString16":          "string16",
	"writeInt":               "int32",
	"writeLong":              "int64",
	"writeFloat":             "float32",
	"writeDouble":            "float64",
	"writeBoolean":           "bool",
	"writeBundle":            "bundle",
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
