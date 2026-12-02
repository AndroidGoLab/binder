package parcelspec

import (
	"testing"

	antlr "github.com/antlr4-go/antlr/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/tools/pkg/javaparser"
)

func parseJavaUnit(t *testing.T, src string) javaparser.ICompilationUnitContext {
	t.Helper()
	lexer := javaparser.NewJavaLexer(antlr.NewInputStream(src))
	parser := javaparser.NewJavaParser(antlr.NewCommonTokenStream(lexer, antlr.TokenDefaultChannel))
	return parser.CompilationUnit()
}

func TestJavaTypeResolver(t *testing.T) {
	packages := JavaPackageTypes{}
	packages.Add("android.content", "ClipData")
	r := newJavaTypeResolver("android.content", parseJavaUnit(t, `
package android.content;
import android.graphics.Rect;
import static android.os.Foo.BAR;
public class Intent implements Parcelable {
    public static final class ShortcutIconResource implements Parcelable {}
}`), packages)
	for name, want := range map[string]string{
		"Rect":         "android.graphics.Rect",
		"ClipData":     "android.content.ClipData",
		"String":       "java.lang.String",
		"CharSequence": "java.lang.CharSequence",
	} {
		got, err := r.resolveImportedOrPackageType(name)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}
}

func TestJavaTypeResolverSamePackageShadowsJavaLang(t *testing.T) {
	packages := JavaPackageTypes{}
	packages.Add("android.app", "String")
	r := newJavaTypeResolver("android.app", parseJavaUnit(t, "package android.app;\nclass A {}"), packages)
	got, err := r.resolveImportedOrPackageType("String")
	require.NoError(t, err)
	assert.Equal(t, "android.app.String", got)
}

func TestJavaTypeResolverRejectsUnprovableNames(t *testing.T) {
	packages := JavaPackageTypes{}
	packages.Add("android.os", "Bundle")
	packages.Add("android.os", "Process")
	r := newJavaTypeResolver("android.app", parseJavaUnit(t, `
package android.app;
import android.os.*;
public class A { static class Entry {} static class B { static class Entry {} } }`), packages)

	got, err := r.resolveImportedOrPackageType("Bundle")
	require.NoError(t, err)
	assert.Equal(t, "android.os.Bundle", got)

	_, err = r.resolveImportedOrPackageType("Process")
	assert.ErrorContains(t, err, "ambiguous", "android.os.Process and java.lang.Process are both imported on demand")
	_, err = r.resolveImportedOrPackageType("Missing")
	assert.ErrorContains(t, err, "not visible")
}

func TestJavaWireBindingsUseLexicalOwner(t *testing.T) {
	const consumer = `package android.app;
import android.precise.Token;
import android.precise.Carrier;
class Probe extends Carrier {
    Token body;
    Carrier.Member member;
    Carrier.Missing invalid;
    public void writeToParcel(Parcel dest, int flags) {
        super.writeToParcel(dest, flags);
        dest.writeTypedObject(body, flags);
        dest.writeTypedObject(member, flags);
        dest.writeTypedObject(invalid, flags);
    }
    static class Sibling {
        static class Token extends android.decoy.Token {}
        Token body;
        public void writeToParcel(Parcel dest, int flags) {
            dest.writeTypedObject(body, flags);
        }
    }
}`
	extractor := NewJavaExtractor()
	var declarations JavaDeclarations
	for _, source := range []string{
		consumer,
		`package android.precise;
class Carrier extends Token { static class Member extends Token {} }
class Token { public void writeToParcel(Parcel dest, int flags) {} }`,
		`package android.decoy;
class Token { public void writeToParcel(Parcel dest, int flags) {} }`,
	} {
		extractor.IndexDeclarations(source, &declarations)
	}
	extractor.Declarations = &declarations
	layouts := extractor.ExtractSpecs(consumer)
	require.Len(t, layouts, 2)
	require.Len(t, layouts[0].Fields, 4)
	require.Len(t, layouts[1].Fields, 1)

	for _, tt := range []struct {
		field               FieldSpec
		declaration, writer string
	}{
		{layouts[0].Fields[0], "android.precise.Carrier", "android.precise.Token"},
		{layouts[0].Fields[1], "android.precise.Token", "android.precise.Token"},
		{layouts[0].Fields[2], "android.precise.Carrier.Member", "android.precise.Token"},
		{layouts[1].Fields[0], "android.app.Probe.Sibling.Token", "android.decoy.Token"},
	} {
		require.NotNil(t, tt.field.Binding, tt.field.Name)
		assert.Empty(t, tt.field.Binding.Error, tt.field.Name)
		assert.Equal(t, tt.declaration, tt.field.Binding.Declaration, tt.field.Name)
		assert.Equal(t, tt.writer, tt.field.Binding.Writer, tt.field.Name)
	}
	require.NotNil(t, layouts[0].Fields[3].Binding)
	assert.Contains(t, layouts[0].Fields[3].Binding.Error, "Carrier.Missing")
	assert.Empty(t, layouts[0].Fields[3].Binding.Writer)
}

func TestJavaBindingsSelectInvokedWriterOverload(t *testing.T) {
	const source = `package android.app;
class Outer {
    Child mChild;
    void writeToParcel(Parcel dest, int flags) {
        mChild.writeToParcel(dest);
        mChild.writeToParcel(dest, flags);
    }
    static class Parent {
        int mPayload;
        void writeToParcel(Parcel dest, int flags) { dest.writeInt(mPayload); }
    }
    static class Child extends Parent {
        int mLayout;
        void writeToParcel(Parcel dest) { dest.writeInt(mLayout); }
    }
}`
	extractor := NewJavaExtractor()
	var declarations JavaDeclarations
	extractor.IndexDeclarations(source, &declarations)
	extractor.Declarations = &declarations
	layouts := extractor.ExtractSpecsWithNotes(source)
	require.Len(t, layouts, 3)
	require.Len(t, layouts[0].Fields, 2)
	inline := layouts[0].Fields[0].Binding
	require.NotNil(t, inline)
	assert.Empty(t, inline.Error)
	assert.True(t, inline.BodyWriter)
	assert.Equal(t, "android.app.Outer.Child", inline.Declaration)
	assert.Equal(t, inline.Declaration, inline.Writer)
	flagged := layouts[0].Fields[1].Binding
	require.NotNil(t, flagged)
	assert.Empty(t, flagged.Error)
	assert.False(t, flagged.BodyWriter)
	assert.Equal(t, inline.Declaration, flagged.Declaration)
	assert.Equal(t, "android.app.Outer.Parent", flagged.Writer)
}
