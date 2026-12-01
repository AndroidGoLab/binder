package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestIncompleteResultHasProxyReturnProvenance checks that other positions retain the base sentinel.
//
// Example: a present out argument cannot be interpreted as a present return value.
func TestIncompleteResultHasProxyReturnProvenance(t *testing.T) {
	t.Parallel()
	mode := &parser.TypeSpecifier{Name: "Mode"}
	decl := &parser.InterfaceDecl{IntfName: "IMode", Methods: []*parser.MethodDecl{{
		MethodName: "get", ReturnType: mode,
		Params: []*parser.ParamDecl{
			{ParamName: "input", Type: mode, Direction: parser.DirectionIn},
			{ParamName: "output", Type: mode, Direction: parser.DirectionOut},
		},
	}}}
	src, err := GenerateInterface(decl, "example", "example.IMode", func(opts *GenOptions) {
		opts.IncompleteCodecs = map[string]bool{"Mode": true}
	})
	require.NoError(t, err)
	dir := t.TempDir()
	interfaceFile := filepath.Join(dir, "interface.go")
	witnessFile := filepath.Join(dir, "provenance_test.go")
	require.NoError(t, os.WriteFile(interfaceFile, src, 0o644))
	require.NoError(t, os.WriteFile(witnessFile, []byte(incompleteResultRuntimeWitness), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", interfaceFile, witnessFile)
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

// incompleteResultRuntimeWitness tests the compiled emitted proxy, not its text.
//
// Example: a null result followed by a present opaque out field reports only the base sentinel.
const incompleteResultRuntimeWitness = `package example

import (
	"context"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// Mode is deliberately nominal.
//
// Example: a present Mode cannot be decoded without a codec.
type Mode struct{}

// modeTransport serves the proxy's reply.
//
// Example: a test selects exactly one result marker and one out marker.
type modeTransport struct {
	binder.VersionAwareTransport
	reply *parcel.Parcel
	calls int
}

// ResolveCode selects the test's lone transaction.
//
// Example: get uses the first Binder call.
func (*modeTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode,error) {
	return binder.FirstCallTransaction,nil
}

// ResolveMethodSignature uses the compiled test signature.
//
// Example: no runtime descriptor adjustment is needed.
func (*modeTransport) ResolveMethodSignature(context.Context, string, string) []string { return nil }
func (*modeTransport) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return binder.MethodMetadata{Code: binder.FirstCallTransaction}, nil
}

// Transact counts calls and returns the handwritten reply.
//
// Example: a present incomplete input fails before Transact.
func (r *modeTransport) Transact(context.Context, uint32, binder.TransactionCode, binder.TransactionFlags,*parcel.Parcel) (*parcel.Parcel,error) {
	r.calls++
	return r.reply,nil
}

// TestWireSentinelProvenance distinguishes a return body from an out body.
//
// Example: an out failure must not masquerade as a present return value.
func TestWireSentinelProvenance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	r := &modeTransport{}
	proxy := NewModeProxy(binder.NewProxyBinder(r,binder.CallerIdentity{},1))
	if _, _, err := proxy.Get(ctx, &Mode{}); !errors.Is(err, parcel.ErrIncompleteCodec) || errors.Is(err, parcel.ErrIncompleteResult) || r.calls != 0 {
		t.Fatalf("input error/calls = %v/%d",err,r.calls)
	}
	for _, tc := range []struct{ ret,out int32; result bool }{{1,0,true},{0,1,false}} {
		r.reply=parcel.New()
		binder.WriteStatus(r.reply,nil)
		r.reply.WriteInt32(tc.ret)
		r.reply.WriteInt32(tc.out)
		if _, _, err := proxy.Get(ctx,nil); !errors.Is(err, parcel.ErrIncompleteCodec) || errors.Is(err, parcel.ErrIncompleteResult)!=tc.result {
			t.Fatalf("return marker %d, out marker %d: %v",tc.ret,tc.out,err)
		}
	}
}
`
