package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestGeneratedIdentityConsumer compiles and exercises generated APIs in a
// temporary workspace, without generating into the source checkout.
//
// Example: two imported Item types remain distinct across a proxy transaction.
func TestGeneratedIdentityConsumer(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	t.Logf("temporary fixture root: %s", root)
	inputs := map[string]string{
		"identityfixture/first/Item.aidl": "package identityfixture.first; parcelable Item { int amount; }",
		"identityfixture/second/Item.aidl": "package identityfixture.second; parcelable Item { long stamp; }",
		"identityfixture/client/IFirst.aidl": "package identityfixture.client; import identityfixture.first.Item; interface IFirst { void send(in Item value); }",
		"identityfixture/client/ISecond.aidl": "package identityfixture.client; import identityfixture.second.Item; interface ISecond { void send(in Item value); }",
		"identityfixture/client/IShadow.aidl": "package identityfixture.client; import identityfixture.first.Item; interface IShadow { parcelable Item { int nested; } void send(in Item value); }",
		"identityfixture/vendorx/FileDescriptor.aidl": "package identityfixture.vendorx; parcelable FileDescriptor { int payload; }",
		"identityfixture/client/IRaw.aidl": "package identityfixture.client; import android.os.ParcelFileDescriptor; interface IRaw { void raw(in FileDescriptor fd); void wrapped(in ParcelFileDescriptor fd); void vendor(in identityfixture.vendorx.FileDescriptor value); }",
	}
	var files []string
	for name, source := range inputs {
		path := filepath.Join(root, "aidl", name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(source), 0o644))
		files = append(files, path)
	}
	specDir := filepath.Join(root, "specs")
	require.NoError(t, runExplicitFiles(specDir, []string{filepath.Join(root, "aidl")}, files, typeCorrectionInput{}))
	legacy := &spec.PackageSpec{
		AIDLPackage: "identityfixture.legacy",
		GoPackage:   "identityfixture/legacy",
		Parcelables: []spec.ParcelableSpec{{
			Name: "LegacyData",
			Fields: []spec.FieldSpec{{Name: "number", Type: spec.TypeRef{Name: "int"}}},
		}},
		Interfaces: []spec.InterfaceSpec{{
			Name: "ILegacy",
			Descriptor: "identityfixture.legacy.ILegacy",
			Methods: []spec.MethodSpec{{
				Name: "send",
				ReturnType: spec.TypeRef{Name: "void"},
				Params: []spec.ParamSpec{{Name: "value", Type: spec.TypeRef{Name: "LegacyData"}, Direction: spec.DirectionIn}},
			}},
		}},
	}
	require.NoError(t, spec.WritePackageSpec(filepath.Join(specDir, "identityfixture", "legacy", "spec.yaml"), legacy))
	generated := filepath.Join(root, "generated")
	generate := exec.Command("go", "run", "../spec2go", "-specs", specDir, "-output", generated)
	output, err := generate.CombinedOutput()
	require.NoError(t, err, "%s", output)

	cwd, err := os.Getwd()
	require.NoError(t, err)
	repoRoot, err := filepath.Abs(filepath.Join(cwd, "../../.."))
	require.NoError(t, err)
	repoRelative, err := filepath.Rel(root, repoRoot)
	require.NoError(t, err)
	var workspace strings.Builder
	workspace.WriteString("go 1.25.0\n\nuse (\n")
	fmt.Fprintf(&workspace, "\t%s\n", strconv.Quote(filepath.ToSlash(repoRelative)))
	for _, pkg := range []string{"first", "second", "client", "legacy", "vendorx"} {
		dir := filepath.Join(generated, "identityfixture", pkg)
		module := "module github.com/AndroidGoLab/binder/identityfixture/" + pkg + "\n\ngo 1.25.0\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(module), 0o644))
		fmt.Fprintf(&workspace, "\t%s\n", strconv.Quote("./"+filepath.ToSlash(filepath.Join("generated", "identityfixture", pkg))))
	}
	consumer := filepath.Join(root, "consumer")
	require.NoError(t, os.MkdirAll(consumer, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(consumer, "go.mod"), []byte("module identityfixture-consumer\n\ngo 1.25.0\n"), 0o644))
	workspace.WriteString("\t\"./consumer\"\n)\n")
	workfile := filepath.Join(root, "go.work")
	require.NoError(t, os.WriteFile(workfile, []byte(workspace.String()), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(consumer, "consumer_test.go"), []byte(generatedIdentityConsumer), 0o644))
	test := exec.Command("go", "test", "./...")
	test.Dir = consumer
	test.Env = append(test.Environ(), "GOWORK="+workfile)
	output, err = test.CombinedOutput()
	require.NoError(t, err, "consumer=%s workfile=%s workspace=%q\n%s", consumer, workfile, workspace.String(), output)
}

// generatedIdentityConsumer is compiled against the generated packages.
//
// Example: its proxy round trip asserts that the intended field survives.
const generatedIdentityConsumer = `package consumer

import (
	"context"
	"os"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/identityfixture/client"
	"github.com/AndroidGoLab/binder/identityfixture/first"
	"github.com/AndroidGoLab/binder/identityfixture/second"
	"github.com/AndroidGoLab/binder/identityfixture/legacy"
	"github.com/AndroidGoLab/binder/identityfixture/vendorx"
)

var _ interface { Send(context.Context, first.Item) error } = (*client.FirstProxy)(nil)
var _ interface { Send(context.Context, second.Item) error } = (*client.SecondProxy)(nil)
var _ interface { Send(context.Context, client.IShadowItem) error } = (*client.ShadowProxy)(nil)
var _ interface { Send(context.Context, legacy.LegacyData) error } = (*legacy.LegacyProxy)(nil)
var _ interface {
	Raw(context.Context, int32) error
	Wrapped(context.Context, int32) error
	Vendor(context.Context, vendorx.FileDescriptor) error
} = (*client.RawProxy)(nil)

type localBinder struct {
	binder.IBinder
	receiver binder.TransactionReceiver
	objectOffset int
}
func (b *localBinder) ResolveCode(_ context.Context, _ string, method string) (binder.TransactionCode, error) {
	switch method {
	case "wrapped":
		return binder.FirstCallTransaction + 1, nil
	case "vendor":
		return binder.FirstCallTransaction + 2, nil
	default:
		return binder.FirstCallTransaction, nil
	}
}
func (b *localBinder) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
 code, err := b.ResolveCode(ctx, string(descriptor), string(method))
 return binder.MethodMetadata{Code: code}, err
}
func (b *localBinder) Transport() binder.VersionAwareTransport { return nil }
func (b *localBinder) Transact(ctx context.Context, code binder.TransactionCode, _ binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	data.SetPosition(0)
	if _, err := data.ReadInterfaceToken(); err != nil { return nil, err }
	b.objectOffset = -1
	if objects := data.Objects(); len(objects) != 0 {
		b.objectOffset = int(objects[0]) - data.Position()
	}
	// A stub receives descriptors through the driver, so dispatch a received view.
	return b.receiver.OnTransaction(ctx, code, parcel.FromReceivedBytes(data.Data(), data.Objects()))
}

type firstServer struct { got first.Item }
func (*firstServer) AsBinder() binder.IBinder { return nil }
func (s *firstServer) Send(_ context.Context, value first.Item) error { s.got = value; return nil }
type secondServer struct { got second.Item }
func (*secondServer) AsBinder() binder.IBinder { return nil }
func (s *secondServer) Send(_ context.Context, value second.Item) error { s.got = value; return nil }
type rawServer struct {
	raw int32
	wrapped int32
	vendor vendorx.FileDescriptor
}
func (*rawServer) AsBinder() binder.IBinder { return nil }
func (s *rawServer) Raw(_ context.Context, fd int32) error { s.raw = fd; return nil }
func (s *rawServer) Wrapped(_ context.Context, fd int32) error { s.wrapped = fd; return nil }
func (s *rawServer) Vendor(_ context.Context, value vendorx.FileDescriptor) error { s.vendor = value; return nil }

func TestProxyAndMarshalIdentity(t *testing.T) {
	t.Parallel()
	a := &firstServer{}
	pa := client.NewFirstProxy(&localBinder{receiver: &client.FirstStub{Impl: a}})
	if err := pa.Send(context.Background(), first.Item{Amount: 123}); err != nil { t.Fatal(err) }
	if a.got.Amount != 123 { t.Fatalf("first transaction got %#v", a.got) }
	b := &secondServer{}
	pb := client.NewSecondProxy(&localBinder{receiver: &client.SecondStub{Impl: b}})
	if err := pb.Send(context.Background(), second.Item{Stamp: 4567890123}); err != nil { t.Fatal(err) }
	if b.got.Stamp != 4567890123 { t.Fatalf("second transaction got %#v", b.got) }
}

func TestFileDescriptorWireIdentity(t *testing.T) {
	t.Parallel()
	reader, writer, err := os.Pipe()
	if err != nil { t.Fatal(err) }
	defer reader.Close()
	defer writer.Close()
	fd := int32(reader.Fd())
	server := &rawServer{}
	local := &localBinder{receiver: &client.RawStub{Impl: server}}
	proxy := client.NewRawProxy(local)
	if err := proxy.Raw(context.Background(), fd); err != nil { t.Fatal(err) }
	if server.raw != fd || local.objectOffset != 0 { t.Fatalf("raw fd=%d object offset=%d", server.raw, local.objectOffset) }
	if err := proxy.Wrapped(context.Background(), fd); err != nil { t.Fatal(err) }
	if server.wrapped != fd || local.objectOffset != 8 { t.Fatalf("wrapped fd=%d object offset=%d", server.wrapped, local.objectOffset) }
	if err := proxy.Vendor(context.Background(), vendorx.FileDescriptor{Payload: 77}); err != nil { t.Fatal(err) }
	if server.vendor.Payload != 77 || local.objectOffset != -1 { t.Fatalf("vendor=%#v object offset=%d", server.vendor, local.objectOffset) }
}
`
