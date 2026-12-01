package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestNilArrayByServerBackend compiles one proxy per server class (java,
// native, vintf) plus a structured parcelable and checks at runtime how
// nil arrays and a nil @nullable parcelable reach the wire, and at source
// level which classes trust compiled transaction codes.
func TestNilArrayByServerBackend(t *testing.T) {
	t.Parallel()
	nullable := []*parser.Annotation{{Name: "nullable"}}
	item := &parser.ParcelableDecl{ParcName: "Item", Fields: []*parser.FieldDecl{
		{FieldName: "values", Type: &parser.TypeSpecifier{Name: "int", IsArray: true}},
		{FieldName: "maybe", Type: &parser.TypeSpecifier{Name: "int", IsArray: true, Annots: nullable}},
	}}
	registry := resolver.NewTypeRegistry()
	registry.RegisterInPackage("example.Item", "example", item)
	opts := []GenOption{WithRegistry(registry), WithCurrentPkg("example")}

	methods := func() []*parser.MethodDecl {
		void := &parser.TypeSpecifier{Name: "void"}
		return []*parser.MethodDecl{{
			MethodName: "plain", ReturnType: void,
			Params: []*parser.ParamDecl{{ParamName: "a", Direction: parser.DirectionIn, Type: &parser.TypeSpecifier{Name: "int", IsArray: true}}},
		}, {
			MethodName: "maybe", ReturnType: void,
			Params: []*parser.ParamDecl{{ParamName: "a", Direction: parser.DirectionIn, Type: &parser.TypeSpecifier{Name: "int", IsArray: true, Annots: nullable}}},
		}, {
			MethodName: "item", ReturnType: void,
			Params: []*parser.ParamDecl{{ParamName: "it", Direction: parser.DirectionIn, Type: &parser.TypeSpecifier{Name: "example.Item", Annots: nullable}}},
		}}
	}
	dir := t.TempDir()
	for _, iface := range []struct {
		decl     *parser.InterfaceDecl
		compiled bool
	}{
		{&parser.InterfaceDecl{IntfName: "IJava", ServerBackend: spec.ServerBackendJava, Methods: methods()}, false},
		{&parser.InterfaceDecl{IntfName: "INative", ServerBackend: spec.ServerBackendNative, Methods: methods()}, false},
		{&parser.InterfaceDecl{IntfName: "IVintf", ServerBackend: spec.ServerBackendNative, Annots: []*parser.Annotation{{Name: "VintfStability"}}, Methods: methods()}, true},
	} {
		src, err := GenerateInterface(iface.decl, "example", "example."+iface.decl.IntfName, opts...)
		require.NoError(t, err)
		require.Equal(t, iface.compiled, strings.Contains(string(src), "ResolveMethodOrCompiled"), iface.decl.IntfName)
		require.NoError(t, os.WriteFile(filepath.Join(dir, strings.ToLower(iface.decl.IntfName)+".go"), src, 0o644))
	}
	src, err := GenerateParcelable(item, "example", "example.Item", opts...)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "item.go"), src, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "witness_test.go"), []byte(nilBackendWitness), 0o644))
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"test", "-p=1"}, files...)...)
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

const nilBackendWitness = `package example

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

type tailTransport struct {
	binder.VersionAwareTransport
	request []byte
}

func (*tailTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}

func (*tailTransport) ResolveMethodSignature(context.Context, string, string) []string { return nil }
func (*tailTransport) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return binder.MethodMetadata{Code: binder.FirstCallTransaction}, nil
}

func (t *tailTransport) Transact(_ context.Context, _ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	t.request = append([]byte(nil), data.Data()...)
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	return reply, nil
}

func lastInt32(b []byte) int32 { return int32(binary.LittleEndian.Uint32(b[len(b)-4:])) }

type arrayProxy interface {
	Plain(context.Context, []int32) error
	Maybe(context.Context, []int32) error
	Item(context.Context, *Item) error
}

func TestNilArrays(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name      string
		newProxy  func(binder.IBinder) arrayProxy
		plainNil  int32
	}{
		{"java", func(b binder.IBinder) arrayProxy { return NewJavaProxy(b) }, -1},
		{"native", func(b binder.IBinder) arrayProxy { return NewNativeProxy(b) }, 0},
		{"vintf", func(b binder.IBinder) arrayProxy { return NewVintfProxy(b) }, 0},
	} {
		tr := &tailTransport{}
		proxy := tc.newProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
		if err := proxy.Plain(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if got := lastInt32(tr.request); got != tc.plainNil {
			t.Fatalf("%s: nil non-@nullable array = %d, want %d", tc.name, got, tc.plainNil)
		}
		if err := proxy.Maybe(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if got := lastInt32(tr.request); got != -1 {
			t.Fatalf("%s: nil @nullable array = %d, want -1", tc.name, got)
		}
		if err := proxy.Item(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if got := lastInt32(tr.request); got != 0 {
			t.Fatalf("%s: nil @nullable parcelable marker = %d, want 0", tc.name, got)
		}
	}
}

// Structured parcelable fields: nil is 0 unless @nullable, whatever the
// reader's backend.
func TestNilParcelableFields(t *testing.T) {
	p := parcel.New()
	if err := (&Item{}).MarshalParcel(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	b := p.Data()
	values := int32(binary.LittleEndian.Uint32(b[len(b)-8:]))
	maybe := lastInt32(b)
	if values != 0 || maybe != -1 {
		t.Fatalf("values=%d maybe=%d, want 0 and -1", values, maybe)
	}
}
`
