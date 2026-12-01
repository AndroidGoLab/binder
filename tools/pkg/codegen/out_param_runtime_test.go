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
	// VintfStability: a stable (NDK/C++) interface, where nil non-@nullable
	// arrays are sent empty.
	decl := &parser.InterfaceDecl{IntfName: "IList", Annots: []*parser.Annotation{{Name: "VintfStability"}}, Methods: []*parser.MethodDecl{{
		MethodName: "list", ReturnType: &parser.TypeSpecifier{Name: "int"},
		Params: []*parser.ParamDecl{
			{ParamName: "counts", Type: intArray, Direction: parser.DirectionInOut},
			{ParamName: "items", Type: intArray, Direction: parser.DirectionOut},
		},
	}, {
		MethodName: "read", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{{ParamName: "ids", Type: intArray, Direction: parser.DirectionIn}},
	}, {
		MethodName: "listFor", ReturnType: &parser.TypeSpecifier{Name: "int"},
		Params: []*parser.ParamDecl{
			{ParamName: "role", Type: &parser.TypeSpecifier{Name: "int"}, Direction: parser.DirectionIn},
			{ParamName: "counts", Type: &parser.TypeSpecifier{Name: "long", IsArray: true}, Direction: parser.DirectionInOut},
			{ParamName: "items", Type: intArray, Direction: parser.DirectionOut},
		},
	}, {
		// android.os.IAidlTest.IntArray wire order: in, out, inout.
		MethodName: "intArray", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{
			{ParamName: "a0", Type: intArray, Direction: parser.DirectionIn},
			{ParamName: "a1", Type: intArray, Direction: parser.DirectionOut},
			{ParamName: "a2", Type: intArray, Direction: parser.DirectionInOut},
		},
	}, {
		MethodName: "readNullable", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{{ParamName: "ids", Direction: parser.DirectionIn,
			Type: &parser.TypeSpecifier{Name: "int", IsArray: true, Annots: []*parser.Annotation{{Name: "nullable"}}}}},
	}, {
		// Two outs a device may reorder.
		MethodName: "outs", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{
			{ParamName: "a", Type: intArray, Direction: parser.DirectionOut},
			{ParamName: "b", Type: &parser.TypeSpecifier{Name: "long", IsArray: true}, Direction: parser.DirectionOut},
		},
	}, {
		// One in a device may extend with parameters we don't compile.
		MethodName: "scalar", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{{ParamName: "x", Type: &parser.TypeSpecifier{Name: "int"}, Direction: parser.DirectionIn}},
	}, {
		MethodName: "empty", ReturnType: &parser.TypeSpecifier{Name: "void"},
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
	"errors"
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
	sig     []string
	api int
}

func (*listTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}

func (t *listTransport) ResolveMethodSignature(context.Context, string, string) []string { return t.sig }
func (t *listTransport) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return binder.MethodMetadata{Code: binder.FirstCallTransaction, Signature: t.sig}, nil
}

func (t *listTransport) APILevel() int { return t.api }
func (t *listTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{APILevel: t.api}
}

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
		result, counts, items, err := proxy.List(ctx, []int32{4}, requested)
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

	// A -1 (null) array in the reply decodes as nil.
	tr.reply = parcel.New()
	binder.WriteStatus(tr.reply, nil)
	tr.reply.WriteInt32(5)
	tr.reply.WriteInt32(-1)
	tr.reply.WriteInt32(-1)
	_, counts, items, err := proxy.List(ctx, []int32{4}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if counts != nil || items != nil {
		t.Fatalf("null reply arrays decoded as counts=%v items=%v", counts, items)
	}

	// Stable interface: a nil non-nullable in array is sent empty; only
	// @nullable sends -1. Java interfaces: see TestJavaNilArrayIsNull.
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

// requestTail returns the last n int32 words of the request.
func requestTail(b []byte, n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		off := len(b) - 4*(n-i)
		out[i] = int32(binary.LittleEndian.Uint32(b[off : off+4]))
	}
	return out
}

// The device signature decides which params the request and reply carry
// and where an out array's length goes; a dropped inout returns its input.
func TestProxyDeviceSignature(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name       string
		sig        []string
		wantCounts []int64
		wantTail   []int32
		reply      func(*parcel.Parcel)
	}{
		{"compiled", nil, []int64{9}, []int32{3, 1, 4, 0, 0}, func(p *parcel.Parcel) {
			p.WriteInt32(5)
			p.WriteInt32(1)
			p.WriteInt64(9)
			p.WriteInt32(2)
			p.WriteInt32(1)
			p.WriteInt32(2)
		}},
		{"dropped", []string{"I", "[I"}, []int64{4}, []int32{3, 0}, func(p *parcel.Parcel) {
			p.WriteInt32(5)
			p.WriteInt32(2)
			p.WriteInt32(1)
			p.WriteInt32(2)
		}},
		{"reordered", []string{"[I", "I"}, []int64{4}, []int32{0, 3}, func(p *parcel.Parcel) {
			p.WriteInt32(5)
			p.WriteInt32(2)
			p.WriteInt32(1)
			p.WriteInt32(2)
		}},
	} {
		tr := &listTransport{sig: tc.sig, reply: parcel.New()}
		binder.WriteStatus(tr.reply, nil)
		tc.reply(tr.reply)
		proxy := NewListProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
		result, counts, items, err := proxy.ListFor(ctx, 3, []int64{4}, 0)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if result != 5 || !slices.Equal(counts, tc.wantCounts) || !slices.Equal(items, []int32{1, 2}) {
			t.Fatalf("%s: result=%d counts=%v items=%v", tc.name, result, counts, items)
		}
		if got := requestTail(tr.request, len(tc.wantTail)); !slices.Equal(got, tc.wantTail) {
			t.Fatalf("%s: request tail = %v, want %v", tc.name, got, tc.wantTail)
		}
	}
}

// IAidlTest.IntArray(in a0, out a1, inout a2): the out length sits between
// the in and inout values, and the reply carries a1 then a2.
func TestProxyIntArrayWireOrder(t *testing.T) {
	ctx := t.Context()
	for _, sig := range [][]string{nil, {"[I", "[I", "[I"}} {
		tr := &listTransport{sig: sig, reply: parcel.New()}
		binder.WriteStatus(tr.reply, nil)
		for _, v := range []int32{2, 1, 2, 1, 9} {
			tr.reply.WriteInt32(v)
		}
		proxy := NewListProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
		a1, a2, err := proxy.IntArray(ctx, []int32{7}, 2, []int32{8})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := requestTail(tr.request, 5), []int32{1, 7, 2, 1, 8}; !slices.Equal(got, want) {
			t.Fatalf("sig=%v request tail = %v, want %v", sig, got, want)
		}
		if !slices.Equal(a1, []int32{1, 2}) || !slices.Equal(a2, []int32{9}) {
			t.Fatalf("sig=%v a1=%v a2=%v", sig, a1, a2)
		}
	}
}

// A device that reorders two outs sends their lengths and reply values in
// its order; each value still lands in its own result.
func TestProxyReorderedOuts(t *testing.T) {
	tr := &listTransport{sig: []string{"[J", "[I"}, reply: parcel.New()}
	binder.WriteStatus(tr.reply, nil)
	tr.reply.WriteInt32(1)
	tr.reply.WriteInt64(77)
	tr.reply.WriteInt32(2)
	tr.reply.WriteInt32(5)
	tr.reply.WriteInt32(6)
	proxy := NewListProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	a, b, err := proxy.Outs(t.Context(), 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := requestTail(tr.request, 2), []int32{1, 2}; !slices.Equal(got, want) {
		t.Fatalf("requested lengths = %v, want %v (device order b, a)", got, want)
	}
	if !slices.Equal(a, []int32{5, 6}) || !slices.Equal(b, []int64{77}) {
		t.Fatalf("a=%v b=%v", a, b)
	}
}

// A device-only primitive slot gets an explicit default; a device-only
// slot of any other type fails before anything is sent.
func TestProxyDeviceOnlySlots(t *testing.T) {
	ctx := t.Context()
	matching := &listTransport{reply: parcel.New()}
	binder.WriteStatus(matching.reply, nil)
	if err := NewListProxy(binder.NewProxyBinder(matching, binder.CallerIdentity{}, 1)).Scalar(ctx, 3); err != nil {
		t.Fatal(err)
	}
	same := &listTransport{sig: []string{"I"}, reply: parcel.New()}
	binder.WriteStatus(same.reply, nil)
	if err := NewListProxy(binder.NewProxyBinder(same, binder.CallerIdentity{}, 1)).Scalar(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(same.request, matching.request) {
		t.Fatalf("matching signature request %x, want %x", same.request, matching.request)
	}

	extra := &listTransport{sig: []string{"I", "Z"}, reply: parcel.New()}
	binder.WriteStatus(extra.reply, nil)
	if err := NewListProxy(binder.NewProxyBinder(extra, binder.CallerIdentity{}, 1)).Scalar(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if got, want := len(extra.request), len(matching.request)+4; got != want {
		t.Fatalf("request length %d, want %d", got, want)
	}
	if got := requestTail(extra.request, 2); !slices.Equal(got, []int32{3, 0}) {
		t.Fatalf("request tail = %v, want [3 0]", got)
	}

	parcelable := &listTransport{sig: []string{"I", "Landroid/foo/Bar;"}}
	err := NewListProxy(binder.NewProxyBinder(parcelable, binder.CallerIdentity{}, 1)).Scalar(ctx, 3)
	if !errors.Is(err, binder.ErrSignatureMismatch) {
		t.Fatalf("err = %v, want ErrSignatureMismatch", err)
	}
	if parcelable.request != nil {
		t.Fatal("request sent despite the signature mismatch")
	}
	ambiguous := &listTransport{sig: []string{"I", "I"}}
	err = NewListProxy(binder.NewProxyBinder(ambiguous, binder.CallerIdentity{}, 1)).Scalar(ctx, 3)
	if !errors.Is(err, binder.ErrSignatureMismatch) || ambiguous.request != nil {
		t.Fatalf("ambiguous device slots sent request %x, err=%v", ambiguous.request, err)
	}
}

func TestProxyKnownEmptyAndUnknownSignatures(t *testing.T) {
	ctx := t.Context()
	unknown := &listTransport{reply: parcel.New()}
	binder.WriteStatus(unknown.reply, nil)
	if err := NewListProxy(binder.NewProxyBinder(unknown, binder.CallerIdentity{}, 1)).Scalar(ctx, 3); err != nil {
		t.Fatal(err)
	}
	knownEmpty := &listTransport{sig: []string{}, reply: parcel.New()}
	binder.WriteStatus(knownEmpty.reply, nil)
	if err := NewListProxy(binder.NewProxyBinder(knownEmpty, binder.CallerIdentity{}, 1)).Scalar(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if len(unknown.request) != 4+len(knownEmpty.request) || lastInt32(unknown.request) != 3 {
		t.Fatalf("unknown request %x, known-empty request %x", unknown.request, knownEmpty.request)
	}
	expanded := &listTransport{sig: []string{"Z"}, reply: parcel.New()}
	binder.WriteStatus(expanded.reply, nil)
	if err := NewListProxy(binder.NewProxyBinder(expanded, binder.CallerIdentity{}, 1)).Empty(ctx); err != nil {
		t.Fatal(err)
	}
	if len(expanded.request) != len(knownEmpty.request)+4 || lastInt32(expanded.request) != 0 {
		t.Fatalf("expanded zero-argument request %x; empty baseline %x", expanded.request, knownEmpty.request)
	}
}

func TestProxyAddedBinderUsesTargetAPI(t *testing.T) {
	const descriptor = "Landroid/os/IBinder;"
	for _, api := range []int{0, 29, 34} {
		tr := &listTransport{sig: []string{descriptor}, api: api, reply: parcel.New()}
		binder.WriteStatus(tr.reply, nil)
		err := NewListProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1)).Empty(t.Context())
		if api == 0 {
			if !errors.Is(err, binder.ErrSignatureMismatch) || tr.request != nil {
				t.Fatalf("unknown API sent %x, err %v", tr.request, err)
			}
			continue
		}
		if err != nil { t.Fatal(err) }
		expected := parcel.New()
		expected.SetTargetAPILevel(api)
		expected.WriteInterfaceToken(DescriptorIList)
		if err := expected.WriteBinderReference(t.Context(), parcel.BinderReference{}); err != nil { t.Fatal(err) }
		if !slices.Equal(tr.request, expected.Data()) { t.Fatalf("API %d: request %x want %x", api, tr.request, expected.Data()) }
	}
}

// listImpl fills the out array to the requested length.
type listImpl struct{ gotLen int }


func (*listImpl) Empty(context.Context) error { return nil }
func (*listImpl) Read(context.Context, []int32) error { return nil }

func (*listImpl) ReadNullable(context.Context, []int32) error { return nil }

func (*listImpl) ListFor(context.Context, int32, []int64, int) (int32, []int64, []int32, error) {
	return 0, nil, nil, nil
}

func (*listImpl) IntArray(context.Context, []int32, int, []int32) ([]int32, []int32, error) {
	return nil, nil, nil
}

func (*listImpl) AsBinder() binder.IBinder { return nil }

func (*listImpl) Outs(context.Context, int, int) ([]int32, []int64, error) { return nil, nil, nil }

func (*listImpl) Scalar(context.Context, int32) error { return nil }

func (l *listImpl) List(_ context.Context, counts []int32, itemsLen int) (int32, []int32, []int32, error) {
	l.gotLen = itemsLen
	items := make([]int32, itemsLen)
	for i := range items {
		items[i] = int32(i + 10)
	}
	counts[0]++
	return 7, counts, items, nil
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
		t.Fatalf("stub passed requested length %d, want 2", impl.gotLen)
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
