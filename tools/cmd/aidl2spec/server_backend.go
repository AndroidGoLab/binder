package main

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

// javaStubRefRE matches a Java class implementing an AIDL interface's
// stub: "extends IFoo.Stub" or "new IFoo.Stub(", optionally qualified.
var javaStubRefRE = regexp.MustCompile(`\b(?:extends|new)\s+([A-Za-z_][\w.]*)\.Stub\b`)

var (
	javaPackageRE = regexp.MustCompile(`^\s*package\s+([\w.]+)\s*;`)
	javaImportRE  = regexp.MustCompile(`^\s*import\s+([\w.]+)\s*;`)
)

// serverBackends decides which AIDL backend serves each interface, which
// sets the wire meaning of a nil array argument (Java accepts a null
// array; NDK/C++ reject one for a non-@nullable parameter).
//
// The rule, in order:
//  1. A vendored Java class implements <Iface>.Stub: java.
//  2. The interface comes from frameworks-base: java.
//  3. Otherwise: native (frameworks-av, frameworks-native, system-*,
//     hardware-interfaces trees, packages-modules-* without a Java
//     implementation).
//
// Known limits: an interface served by both backends (IDumpstate is
// implemented by the C++ dumpstate and by BugreportManagerServiceImpl)
// resolves to java, so nil arrays sent to the C++ server fail its
// non-null check; a Java server outside the vendored trees and outside
// frameworks-base (an OEM service) resolves to native.
type serverBackends struct {
	root      string
	javaStubs map[string]bool
}

// loadServerBackends scans every vendored Java source under root for
// stub implementations. Test sources are skipped so mocks do not make
// a native interface look Java-served.
func loadServerBackends(root string) (*serverBackends, error) {
	b := &serverBackends{root: root, javaStubs: map[string]bool{}}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && isJavaTestDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".java") {
			return nil
		}
		return b.scanJavaFile(path)
	})
	return b, err
}

func isJavaTestDir(name string) bool {
	switch name {
	case "test", "tests", "testing", "androidTest":
		return true
	}
	return false
}

// scanJavaFile records every interface whose stub the file implements,
// resolving simple names through the file's imports and package.
func (b *serverBackends) scanJavaFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var refs []string
	pkg := ""
	imports := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if m := javaPackageRE.FindStringSubmatch(line); m != nil {
			pkg = m[1]
			continue
		}
		if m := javaImportRE.FindStringSubmatch(line); m != nil {
			imports[m[1][strings.LastIndex(m[1], ".")+1:]] = m[1]
			continue
		}
		for _, m := range javaStubRefRE.FindAllStringSubmatch(line, -1) {
			refs = append(refs, m[1])
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	for _, ref := range refs {
		b.javaStubs[resolveJavaName(ref, pkg, imports)] = true
	}
	return nil
}

// resolveJavaName qualifies a Java type reference. A name whose first
// segment starts lower-case is already package-qualified.
//
// Example: "IFoo.Bar" with "import a.b.IFoo;" resolves to "a.b.IFoo.Bar".
func resolveJavaName(ref, pkg string, imports map[string]string) string {
	first, rest, _ := strings.Cut(ref, ".")
	if first != "" && first[0] >= 'a' && first[0] <= 'z' {
		return ref
	}
	qualified := imports[first]
	if qualified == "" {
		qualified = first
		if pkg != "" {
			qualified = pkg + "." + first
		}
	}
	if rest != "" {
		qualified += "." + rest
	}
	return qualified
}

// backend returns the server backend of the interface qualifiedName
// defined in filename, or "" when filename lies outside the corpus.
func (b *serverBackends) backend(qualifiedName, filename string) string {
	if b == nil {
		return ""
	}
	if b.javaStubs[qualifiedName] {
		return spec.ServerBackendJava
	}
	relative, err := filepath.Rel(b.root, filename)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return ""
	}
	tree, _, _ := strings.Cut(filepath.ToSlash(relative), "/")
	if tree == "frameworks-base" {
		return spec.ServerBackendJava
	}
	return spec.ServerBackendNative
}
