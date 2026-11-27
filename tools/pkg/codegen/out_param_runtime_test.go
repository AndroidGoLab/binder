package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestOutParamsRoundTrip compiles a generated proxy and stub with inout and
// out array parameters and checks the AIDL out-array protocol at runtime.
//
// Example: listAudioPorts(inout Int count, out AudioPortFw[] ports).
func TestOutParamsRoundTrip(t *testing.T) {
	t.Parallel()
	intArray := &parser.TypeSpecifier{Name: "int", IsArray: true}
	decl := &parser.InterfaceDecl{IntfName: "IList", Methods: []*parser.MethodDecl{{
		MethodName: "list", ReturnType: &parser.TypeSpecifier{Name: "int"},
		Params: []*parser.ParamDecl{
			{ParamName: "counts", Type: intArray, Direction: parser.DirectionInOut},
			{ParamName: "items", Type: intArray, Direction: parser.DirectionOut},
		},
	}, {
		MethodName: "read", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params:     []*parser.ParamDecl{{ParamName: "ids", Type: intArray, Direction: parser.DirectionIn}},
	}, {
		MethodName: "readNullable", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{{ParamName: "ids", Direction: parser.DirectionIn,
			Type: &parser.TypeSpecifier{Name: "int", IsArray: true, Annots: []*parser.Annotation{{Name: "nullable"}}}}},
	}}}
	src, err := GenerateInterface(decl, "example", "example.IList")
	require.NoError(t, err)
	dir := t.TempDir()
	interfaceFile := filepath.Join(dir, "interface.go")
	witnessFile := filepath.Join(dir, "out_param_test.go")
	require.NoError(t, os.WriteFile(interfaceFile, src, 0o644))
	require.NoError(t, os.WriteFile(witnessFile, []byte(outParamRuntimeWitness), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", interfaceFile, witnessFile)
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

// outParamRuntimeWitness exercises the compiled proxy and stub.
//
// Example: a nil out slice requests zero elements, never the -1 null length.
const outParamRuntimeWitness = `package example

import (
	"context"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// listTransport records the request and returns a prepared reply.
type listTransport struct {
	binder.VersionAwareTransport
	request []byte
	reply   *parcel.Parcel
}

func (*listTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}

func (*listTransport) ResolveMethodSignature(context.Context, string, string) []string { return nil }

func (t *listTransport) Transact(_ context.Context, _ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	t.request = append([]byte(nil), data.Data()...)
	return t.reply, nil
}

func lastInt32(b []byte) int32 { return int32(binary.LittleEndian.Uint32(b[len(b)-4:])) }

func reply() *parcel.Parcel {
	p := parcel.New()
	binder.WriteStatus(p, nil)
	p.WriteInt32(5)
	p.WriteInt32(1)
	p.WriteInt32(9)
	p.WriteInt32(2)
	p.WriteInt32(1)
	p.WriteInt32(2)
	return p
}

func TestProxyOutParams(t *testing.T) {
	ctx := t.Context()
	tr := &listTransport{}
	proxy := NewListProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	for _, requested := range []int{0, 3} {
		tr.reply = reply()
		counts := []int32{4}
		var items []int32
		if requested > 0 {
			items = make([]int32, requested)
		}
		result, err := proxy.List(ctx, &counts, &items)
		if err != nil {
			t.Fatal(err)
		}
		if got := lastInt32(tr.request); got != int32(requested) {
			t.Fatalf("requested out length = %d, want %d", got, requested)
		}
		if result != 5 || !slices.Equal(counts, []int32{9}) || !slices.Equal(items, []int32{1, 2}) {
			t.Fatalf("result=%d counts=%v items=%v", result, counts, items)
		}
	}
	if _, err := proxy.List(ctx, nil, nil); err == nil {
		t.Fatal("nil destinations accepted")
	}

	// A nil non-nullable in array is sent empty; only @nullable sends -1.
	tr.reply = parcel.New()
	binder.WriteStatus(tr.reply, nil)
	if err := proxy.Read(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := lastInt32(tr.request); got != 0 {
		t.Fatalf("nil non-nullable array length = %d, want 0", got)
	}
	tr.reply = parcel.New()
	binder.WriteStatus(tr.reply, nil)
	if err := proxy.ReadNullable(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := lastInt32(tr.request); got != -1 {
		t.Fatalf("nil @nullable array length = %d, want -1", got)
	}
}

// listImpl fills the out array the stub allocated.
type listImpl struct{ gotLen int }

func (*listImpl) Read(context.Context, []int32) error { return nil }

func (*listImpl) ReadNullable(context.Context, []int32) error { return nil }

func (*listImpl) AsBinder() binder.IBinder { return nil }

func (l *listImpl) List(_ context.Context, counts *[]int32, items *[]int32) (int32, error) {
	l.gotLen = len(*items)
	for i := range *items {
		(*items)[i] = int32(i + 10)
	}
	(*counts)[0]++
	return 7, nil
}

func TestStubOutParams(t *testing.T) {
	ctx := t.Context()
	impl := &listImpl{}
	stub := &ListStub{Impl: impl}
	data := parcel.New()
	data.WriteInterfaceToken(DescriptorIList)
	data.WriteInt32(1)
	data.WriteInt32(4)
	data.WriteInt32(2) // requested out length
	data.SetPosition(0)
	r, err := stub.OnTransaction(ctx, binder.FirstCallTransaction, data)
	if err != nil {
		t.Fatal(err)
	}
	if impl.gotLen != 2 {
		t.Fatalf("stub allocated %d out elements, want 2", impl.gotLen)
	}
	r.SetPosition(0)
	if err := binder.ReadStatus(r); err != nil {
		t.Fatal(err)
	}
	var got []int32
	for i := 0; i < 6; i++ {
		v, err := r.ReadInt32()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	if want := []int32{7, 1, 5, 2, 10, 11}; !slices.Equal(got, want) {
		t.Fatalf("reply = %v, want %v", got, want)
	}
}
`
