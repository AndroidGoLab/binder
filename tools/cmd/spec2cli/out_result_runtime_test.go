package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/codegen"
	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

// TestGeneratedCLIRejectsIncompleteOut runs a generated command and proxy together.
//
// Example: a present nominal OUT value must not print a successful result.
func TestGeneratedCLIRejectsIncompleteOut(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	project, err := filepath.Abs("../../..")
	require.NoError(t, err)
	project, err = filepath.EvalSymlinks(project)
	require.NoError(t, err)
	projectRef, err := filepath.Rel(root, project)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/outfixture\n\ngo 1.25.0\n"), 0o644))
	workspace := filepath.Join(root, "go.work")
	require.NoError(t, os.WriteFile(workspace, []byte("go 1.25.0\n\nuse (\n.\n"+filepath.ToSlash(projectRef)+"\n)\n"), 0o644))
	mode := &parser.TypeSpecifier{Name: "Mode"}
	decl := &parser.InterfaceDecl{IntfName: "IMode", Methods: []*parser.MethodDecl{{
		MethodName: "get", ReturnType: mode,
		Params: []*parser.ParamDecl{{ParamName: "output", Type: mode, Direction: parser.DirectionOut}},
	}}}
	proxy, err := codegen.GenerateInterface(decl, "endpoint", "endpoint.IMode",
		// Keep Mode nominal so the generated OUT decoder must reject present payloads.
		//
		// Example: zero remains a valid OUT marker.
		func(opts *codegen.GenOptions) { opts.IncompleteCodecs = map[string]bool{"Mode": true} })
	require.NoError(t, err)
	endpoint := filepath.Join(root, "endpoint")
	require.NoError(t, os.Mkdir(endpoint, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(endpoint, "proxy.go"), proxy, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(endpoint, "mode.go"), []byte("package endpoint\ntype Mode struct{}\n"), 0o644))
	iface := &interfaceInfo{Descriptor: "endpoint.IMode", ImportPath: "example.org/outfixture/endpoint", ProxyConstructor: "NewModeProxy"}
	gc := &genContext{iface: iface, ifaceAlias: "endpoint", importAliases: map[string]string{iface.ImportPath: "endpoint"}, aliasCounts: map[string]int{"endpoint": 1}}
	var src bytes.Buffer
	src.WriteString(outRuntimeImports)
	writeMethodCmd(&src, iface, "endpoint", methodInfo{Name: "Get", ReturnType: "*Mode", Params: []paramInfo{{Name: "output", Type: "*Mode", IsOut: true, IsDestination: true}}}, gc)
	src.WriteString(outRuntimeWitness)
	require.NoError(t, os.WriteFile(filepath.Join(root, "out_test.go"), src.Bytes(), 0o644))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", ".")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOGC=50", "GOWORK="+workspace)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

// outRuntimeImports lists the generated command and fixture dependencies.
//
// Example: conn.WithTransport runs discovery through a local fixture transport.
const outRuntimeImports = `package outfixture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"example.org/outfixture/endpoint"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/cmd/bindercli/conn"
	"github.com/AndroidGoLab/binder/cmd/bindercli/discovery"
	"github.com/AndroidGoLab/binder/cmd/bindercli/output"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/spf13/cobra"
)
`

// outRuntimeWitness checks real Cobra execution against the generated proxy.
//
// Example: only a null OUT body permits a successful result.
const outRuntimeWitness = `
// transport supplies discovery and the two reply markers.
//
// Example: a null return does not hide a present undecodable OUT value.
type transport struct {
	binder.VersionAwareTransport
	marker int32
}

// APILevel selects the unversioned fixture interface.
//
// Example: the generated proxy uses its static reply shape.
func (*transport) APILevel() int { return 0 }

// ResolveCode selects the only fixture operation.
//
// Example: discovery and the generated proxy need no device code table.
func (*transport) ResolveCode(
	context.Context,
	string,
	string,
) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}
func (*transport) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	return binder.MethodMetadata{Code: binder.FirstCallTransaction}, nil
}

// Transact returns status followed by discovery or generated-reply data.
//
// Example: handle 7 receives a null return marker then the configured OUT marker.
func (t *transport) Transact(
	_ context.Context,
	handle uint32,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	p := parcel.New()
	binder.WriteStatus(p, nil)
	if handle == 0 {
		p.WriteStrongBinder(7)
	} else {
		p.WriteInt32(0)
		p.WriteInt32(t.marker)
	}
	return p, nil
}

// TestOut distinguishes a null result from a local decode failure.
//
// Example: OUT marker 1 yields no success output even though the return is null.
func TestOut(t *testing.T) {
	t.Parallel()
	for _, marker := range []int32{0, 1} {
		var out bytes.Buffer
		cmd := newCmdEndpointIMode_Get()
		cmd.PersistentFlags().String("format", "json", "")
		cmd.SetOut(&out)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs([]string{"--service-name=mode"})
		err := cmd.ExecuteContext(conn.WithTransport(t.Context(), &transport{marker: marker}))
		if marker == 0 {
			// The out value prints next to the result.
			if err != nil || out.String() != "{\"output\":null,\"result\":null}\n" {
				t.Fatalf("null OUT: %v %q", err, out.String())
			}
			continue
		}
		if !errors.Is(err, parcel.ErrIncompleteCodec) || errors.Is(err, parcel.ErrIncompleteResult) || out.Len() != 0 {
			t.Fatalf("present OUT: %v %q", err, out.String())
		}
	}
}
`
