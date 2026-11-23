package codegen

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	aidlparser "github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/stretchr/testify/require"
)

// TestGenerateAllNestedDefinitionUsesOwningPackage preserves nested ownership.
//
// Example: Vendor.Pkg.outer.Inner generates OuterInner in Vendor/Pkg.
func TestGenerateAllNestedDefinitionUsesOwningPackage(t *testing.T) {
	t.Parallel()
	doc, err := aidlparser.Parse("outer.aidl", []byte(`package Vendor.Pkg; parcelable outer { parcelable Inner { int value; } }`))
	require.NoError(t, err)
	r := resolver.New(nil)
	require.NoError(t, r.ResolveDocument(doc, "outer.aidl"))
	root := t.TempDir()
	require.NoError(t, NewGenerator(r, root).GenerateAll())
	file := filepath.Join(root, "Vendor", "Pkg", AIDLToGoFileName("outer.Inner"))
	generated, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	require.NoError(t, err)
	require.Equal(t, "Pkg", generated.Name.Name)
}

// TestGenerateFileRejectsAmbiguousImports checks direct generation preflight.
//
// Example: conflicting Item imports fail before any output is generated.
func TestGenerateFileRejectsAmbiguousImports(t *testing.T) {
	t.Parallel()
	doc, err := aidlparser.Parse("client.aidl", []byte(`package client; import first.Item; import second.Item; interface ITest { void send(in Item value); }`))
	require.NoError(t, err)
	r := resolver.New(nil)
	r.SetSkipUnresolved(true)
	err = NewGenerator(r, t.TempDir()).GenerateFile(doc)
	require.ErrorContains(t, err, "conflicting imports")
}

// TestWindowConfigurationStandaloneAndAggregateOwnership tests the two generation plans.
//
// Example: a standalone codec runs from its generated file without an installed shared body.
func TestWindowConfigurationStandaloneAndAggregateOwnership(t *testing.T) {
	t.Parallel()
	doc, err := aidlparser.Parse("WindowConfiguration.aidl", []byte("package android.app; parcelable WindowConfiguration; parcelable Container;"))
	require.NoError(t, err)
	decl := doc.Definitions[0].(*aidlparser.ParcelableDecl)
	decl.Fields = []*aidlparser.FieldDecl{{FieldName: "State", Type: &aidlparser.TypeSpecifier{Name: "int"}}}
	decl.JavaWireFormat = []aidlparser.JavaWireField{{Name: "State", WriteMethod: "int32"}}
	container := doc.Definitions[1].(*aidlparser.ParcelableDecl)
	container.Fields = []*aidlparser.FieldDecl{{FieldName: "Tail", Type: &aidlparser.TypeSpecifier{Name: "int"}}}
	container.JavaWireFormat = []aidlparser.JavaWireField{
		{Name: "Window", WriteMethod: "delegate", GoType: windowConfigurationIdentity},
		{Name: "Tail", WriteMethod: "int32"},
	}
	r := resolver.New(nil)
	root := t.TempDir()
	g := NewGenerator(r, root)
	require.NoError(t, g.GenerateFile(doc))
	pkg := filepath.Join(root, "android", "app")
	graph := &ImportGraph{Edges: map[string]map[string]bool{}}
	graphBody, err := g.generateDefinition(container, "app", "android.app.Container", WithImportGraph(graph))
	require.NoError(t, err)
	test := filepath.Join(pkg, "body_test.go")
	require.NoError(t, os.WriteFile(test, []byte(`package app

import (
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

// TestLocalBody runs the standalone codec.
//
// Example: State is written as one scalar.
func TestLocalBody(t *testing.T) {
	t.Parallel()
	p := parcel.New()
	v := Container{Window: WindowConfiguration{State: 42}, Tail: 73}
	if err := v.MarshalParcel(t.Context(), p); err != nil || string(p.Data()) != "\x2a\x00\x00\x00\x49\x00\x00\x00" {
		t.Fatalf("marshal: %v (%x)", err, p.Data())
	}
	p = parcel.FromBytes(p.Data())
	var decoded Container
	if err := decoded.UnmarshalParcel(p); err != nil || decoded != v || p.Position() != 8 {
		t.Fatalf("unmarshal: %v (%+v at %d)", err, decoded, p.Position())
	}
}
`), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", filepath.Join(pkg, "windowconfiguration.go"), filepath.Join(pkg, "container.go"), test)
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	// Supply a deliberately incompatible leaf so an incorrect redirect compiles
	// and fails the wire assertion, rather than failing to find an import.
	require.NoError(t, os.WriteFile(filepath.Join(pkg, "container.go"), graphBody, 0o644))
	wide := *decl
	wide.Fields = []*aidlparser.FieldDecl{{FieldName: "State", Type: &aidlparser.TypeSpecifier{Name: "long"}}}
	wide.JavaWireFormat = []aidlparser.JavaWireField{{Name: "State", WriteMethod: "int64"}}
	wideLeaf, err := g.generateDefinition(&wide, "windowconfiguration", windowConfigurationIdentity)
	require.NoError(t, err)
	require.NoError(t, writeOutputFile(filepath.Join(root, windowConfigurationGoPackage), "windowconfiguration.go", wideLeaf))
	linkWindowFixtureRuntime(t, root)
	require.NoError(t, os.WriteFile(test, []byte(windowConfigurationGraphWitness), 0o644))
	cmd = exec.CommandContext(t.Context(), "go", "test", "-p=1", "./android/app")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOGC=50", "GOWORK=off")
	output, err = cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)

	reduced := resolver.New(nil)
	reducedDoc := *doc
	reducedDoc.Definitions = []aidlparser.Definition{container}
	require.NoError(t, reduced.ResolveDocument(&reducedDoc, "container.aidl"))
	require.ErrorContains(t, NewGenerator(reduced, t.TempDir()).GenerateAll(), "android.app.Container.Window requires a modeled android.app.WindowConfiguration codec")

	skipped := resolver.New(nil)
	skippedDoc := *doc
	skippedOwner := *decl
	skippedOwner.Fields = nil
	collision := *decl
	collision.ParcName = "windowConfiguration"
	skippedDoc.Definitions = []aidlparser.Definition{&skippedOwner, &collision, container}
	require.NoError(t, skipped.ResolveDocument(&skippedDoc, "skipped.aidl"))
	require.ErrorContains(t, NewGenerator(skipped, t.TempDir()).GenerateAll(), "android.app.Container.Window requires a modeled android.app.WindowConfiguration codec")

	aggregate := t.TempDir()
	require.NoError(t, NewGenerator(r, aggregate).GenerateAll())
	linkWindowFixtureRuntime(t, aggregate)
	require.NoError(t, os.WriteFile(filepath.Join(aggregate, "ownership_test.go"), []byte(windowConfigurationAggregateWitness), 0o644))
	cmd = exec.CommandContext(t.Context(), "go", "test", "-p=1", ".")
	cmd.Dir = aggregate
	cmd.Env = append(os.Environ(), "GOGC=50", "GOWORK=off")
	output, err = cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

// linkWindowFixtureRuntime links only the maintained runtime into an isolated module.
//
// Example: generated delegates cannot find an installed Android package.
func linkWindowFixtureRuntime(t *testing.T, aggregate string) {
	t.Helper()
	for _, name := range []string{"go.mod", "go.sum"} {
		body, err := os.ReadFile(filepath.Join("../../..", name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(aggregate, name), body, 0o644))
	}
	source, err := filepath.Abs("../../../parcel")
	require.NoError(t, err)
	entries, err := filepath.Glob(filepath.Join(source, "*.go"))
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	runtime := filepath.Join(aggregate, "parcel")
	require.NoError(t, os.Mkdir(runtime, 0o755))
	for _, path := range entries {
		if !strings.HasSuffix(path, "_test.go") {
			require.NoError(t, os.Symlink(path, filepath.Join(runtime, filepath.Base(path))))
		}
	}
}

// windowConfigurationAggregateWitness checks aliases and delegates from an isolated invocation.
//
// Example: the split alias can be assigned directly to the canonical delegate field.
const windowConfigurationAggregateWitness = `package ownership

import (
	"testing"

	"github.com/AndroidGoLab/binder/android/app"
	split "github.com/AndroidGoLab/binder/android/app/types"
	leaf "github.com/AndroidGoLab/binder/android/app/windowconfiguration"
	"github.com/AndroidGoLab/binder/parcel"
)

// TestSharedBody proves assignability and the delegated wire framing.
//
// Example: both aliases have the leaf's value and exactly one int32 on the wire.
func TestSharedBody(t *testing.T) {
	t.Parallel()
	var canonical app.WindowConfiguration = leaf.WindowConfiguration{State: 42}
	var splitValue split.WindowConfiguration = canonical
	value := app.Container{Window: splitValue, Tail: 73}
	p := parcel.New()
	if err := value.MarshalParcel(t.Context(), p); err != nil || string(p.Data()) != "\x2a\x00\x00\x00\x49\x00\x00\x00" {
		t.Fatalf("marshal: %v (%x)", err, p.Data())
	}
	p = parcel.FromBytes(p.Data())
	var decoded app.Container
	if err := decoded.UnmarshalParcel(p); err != nil || decoded != value || p.Position() != 8 {
		t.Fatalf("unmarshal: %v (%+v at %d)", err, decoded, p.Position())
	}
}
`

// windowConfigurationGraphWitness checks the graph-only delegate's wire.
//
// Example: an unintended int64 leaf would consume the int32 follower.
const windowConfigurationGraphWitness = `package app

import (
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

// TestGraphOnlyWire checks that a graph alone cannot rebind the in-document delegate.
//
// Example: the int32 follower remains at offset 4.
func TestGraphOnlyWire(t *testing.T) {
	t.Parallel()
	wire := "\x2a\x00\x00\x00\x49\x00\x00\x00"
	p := parcel.FromBytes([]byte(wire))
	var value Container
	if err := value.UnmarshalParcel(p); err != nil || value.Tail != 73 || p.Position() != len(wire) {
		t.Fatalf("graph-only wire: %v (tail %d at %d)", err, value.Tail, p.Position())
	}
	out := parcel.New()
	if err := value.MarshalParcel(t.Context(), out); err != nil || string(out.Data()) != wire {
		t.Fatalf("marshal: %v (%x)", err, out.Data())
	}
}
`
