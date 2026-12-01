package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestJavaNilArrayIsNull compiles a proxy for a Java (non-VintfStability)
// interface: Java servers accept null arrays even without @nullable and may
// treat null specially (e.g. IAppOpsService.getPackagesForOps(null) returns
// every op), so nil stays null (-1) while an empty slice sends 0.
func TestJavaNilArrayIsNull(t *testing.T) {
	t.Parallel()
	decl := &parser.InterfaceDecl{IntfName: "IOps", Methods: []*parser.MethodDecl{{
		MethodName: "getPackagesForOps", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{{ParamName: "ops", Direction: parser.DirectionIn,
			Type: &parser.TypeSpecifier{Name: "int", IsArray: true}}},
	}, {
		MethodName: "getBytes", ReturnType: &parser.TypeSpecifier{Name: "void"},
		Params: []*parser.ParamDecl{{ParamName: "data", Direction: parser.DirectionIn,
			Type: &parser.TypeSpecifier{Name: "byte", IsArray: true}}},
	}}}
	src, err := GenerateInterface(decl, "example", "example.IOps")
	require.NoError(t, err)
	dir := t.TempDir()
	interfaceFile := filepath.Join(dir, "interface.go")
	witnessFile := filepath.Join(dir, "nil_array_test.go")
	require.NoError(t, os.WriteFile(interfaceFile, src, 0o644))
	require.NoError(t, os.WriteFile(witnessFile, []byte(javaNilArrayWitness), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", interfaceFile, witnessFile)
	cmd.Env = append(os.Environ(), "GOGC=50")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

// javaNilArrayWitness checks the request tail of the compiled Java proxy.
const javaNilArrayWitness = `package example

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

type opsTransport struct {
	binder.VersionAwareTransport
	request []byte
}

func (*opsTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}

func (*opsTransport) ResolveMethodSignature(context.Context, string, string) []string { return nil }
func (*opsTransport) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return binder.MethodMetadata{Code: binder.FirstCallTransaction}, nil
}

func (t *opsTransport) Transact(_ context.Context, _ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	t.request = append([]byte(nil), data.Data()...)
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	return reply, nil
}

func lastInt32(b []byte) int32 { return int32(binary.LittleEndian.Uint32(b[len(b)-4:])) }

func TestJavaNilArray(t *testing.T) {
	ctx := t.Context()
	tr := &opsTransport{}
	proxy := NewOpsProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
	if err := proxy.GetPackagesForOps(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := lastInt32(tr.request); got != -1 {
		t.Fatalf("nil int[] length = %d, want -1 (null)", got)
	}
	if err := proxy.GetPackagesForOps(ctx, []int32{}); err != nil {
		t.Fatal(err)
	}
	if got := lastInt32(tr.request); got != 0 {
		t.Fatalf("empty int[] length = %d, want 0", got)
	}
	if err := proxy.GetBytes(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := lastInt32(tr.request); got != -1 {
		t.Fatalf("nil byte[] length = %d, want -1 (null)", got)
	}
}
`
