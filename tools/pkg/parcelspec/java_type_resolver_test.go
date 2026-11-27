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
		"Rect":                        "android.graphics.Rect",
		"ClipData":                    "android.content.ClipData",
		"Intent":                      "android.content.Intent",
		"ShortcutIconResource":        "android.content.Intent.ShortcutIconResource",
		"Intent.ShortcutIconResource": "android.content.Intent.ShortcutIconResource",
		"String":                      "java.lang.String",
		"CharSequence":                "java.lang.CharSequence",
	} {
		got, err := r.Resolve(name)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}
}

func TestJavaTypeResolverSamePackageShadowsJavaLang(t *testing.T) {
	packages := JavaPackageTypes{}
	packages.Add("android.app", "String")
	r := newJavaTypeResolver("android.app", parseJavaUnit(t, "package android.app;\nclass A {}"), packages)
	got, err := r.Resolve("String")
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

	got, err := r.Resolve("Bundle")
	require.NoError(t, err)
	assert.Equal(t, "android.os.Bundle", got)

	_, err = r.Resolve("Process")
	assert.ErrorContains(t, err, "ambiguous", "android.os.Process and java.lang.Process are both imported on demand")
	_, err = r.Resolve("Missing")
	assert.ErrorContains(t, err, "not visible")
	_, err = r.Resolve("Entry")
	assert.ErrorContains(t, err, "more than once")
}
