package main

import (
	"crypto/sha256"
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

// TestCorrectionSourceToConsumer exercises occurrence corrections through the
// real AIDL converter, YAML, Go generator, and generated proxy wire path.
//
// Example: a source-proven AttributionSource must not bind to a loaded rival.
func TestCorrectionSourceToConsumer(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	t.Logf("temporary correction fixture root: %s", root)
	current := "package correctionfixture.svc; interface IService { void send(in AttributionSource source); void sendList(in List<AttributionSource> sources); }"
	baseline := "package correctionfixture.svc; interface IService { void send(in AttributionSource source, int oldOnly); void sendList(in List<AttributionSource> sources); }"
	target := "package correctionfixture.good; parcelable AttributionSource { int value; }"
	rival := "package correctionfixture.rival; parcelable AttributionSource { long wrong; }"
	const servicePath = "correctionfixture/svc/IService.aidl"
	var records strings.Builder
	records.WriteString("corrections:\n")
	for _, corpus := range []struct{ version, source, target string }{
		{"current", current, "good"},
		{"api35", baseline, "good"},
		{"changed", current, "rival"},
	} {
		corpusRoot := filepath.Join(root, corpus.version)
		for path, content := range map[string]string{
			servicePath: corpus.source,
			"correctionfixture/good/AttributionSource.aidl": target,
			"correctionfixture/rival/AttributionSource.aidl": rival,
		} {
			name := filepath.Join(corpusRoot, path)
			require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o755))
			require.NoError(t, os.WriteFile(name, []byte(content), 0o644))
		}
		digest := sha256.Sum256([]byte(corpus.source))
		fmt.Fprintf(&records, `  - version: %s
    document: %s
    source_sha256: %x
    owner: correctionfixture.svc.IService
    method: send
    parameter: 0
    type_args: []
    expected: {name: AttributionSource, array: false, fixed_size: '', type_args: []}
    binding: {canonical: correctionfixture.%s.AttributionSource, package: correctionfixture.%s, type: AttributionSource}
    evidence: https://example.invalid/correction-fixture
`, corpus.version, servicePath, digest, corpus.target, corpus.target)
		fmt.Fprintf(&records, `  - version: %s
    document: %s
    source_sha256: %x
    owner: correctionfixture.svc.IService
    method: sendList
    parameter: 0
    type_args: [0]
    expected:
      name: List
      array: false
      fixed_size: ''
      type_args:
        - {name: AttributionSource, array: false, fixed_size: '', type_args: []}
    binding: {canonical: correctionfixture.%s.AttributionSource, package: correctionfixture.%s, type: AttributionSource}
    evidence: https://example.invalid/correction-fixture
`, corpus.version, servicePath, digest, corpus.target, corpus.target)
	}
	manifest := filepath.Join(root, "corrections.yaml")
	require.NoError(t, os.WriteFile(manifest, []byte(records.String()), 0o644))
	binary := filepath.Join(root, "aidl2spec")
	build := exec.Command("go", "build", "-o", binary, ".")
	output, err := build.CombinedOutput()
	require.NoError(t, err, "%s", output)

	// Exercise the no-correction baseline and a corrected source with a rival
	// present but the intended declaration unavailable.
	currentRoot := filepath.Join(root, "current")
	service := filepath.Join(currentRoot, servicePath)
	rivalFile := filepath.Join(currentRoot, "correctionfixture/rival/AttributionSource.aidl")
	uncorrectedDir := filepath.Join(root, "uncorrected")
	uncorrected := exec.Command(binary, "-I", currentRoot, "-output", uncorrectedDir, service, rivalFile)
	output, err = uncorrected.CombinedOutput()
	require.NoError(t, err, "%s", output)
	uncorrectedSpec, err := spec.ReadPackageSpec(filepath.Join(uncorrectedDir, "correctionfixture/svc/spec.yaml"))
	require.NoError(t, err)
	require.NotNil(t, uncorrectedSpec.Interfaces[0].Methods[0].Params[0].Type.Binding)
	require.True(t, uncorrectedSpec.Interfaces[0].Methods[0].Params[0].Type.Binding.Unresolved)

	missingDir := filepath.Join(root, "missing")
	missing := exec.Command(binary, "-I", currentRoot, "-output", missingDir, "-type-bindings", manifest, "-corpus-root", currentRoot, "-corpus-version", "current", service, rivalFile)
	output, err = missing.CombinedOutput()
	require.NoError(t, err, "%s", output)
	missingSpec, err := spec.ReadPackageSpec(filepath.Join(missingDir, "correctionfixture/svc/spec.yaml"))
	require.NoError(t, err)
	require.Equal(t, "correctionfixture.good.AttributionSource", missingSpec.Interfaces[0].Methods[0].Params[0].Type.Binding.Canonical)
	require.Equal(t, "correctionfixture.good.AttributionSource", missingSpec.Interfaces[0].Methods[1].Params[0].Type.TypeArgs[0].Binding.Canonical)

	// Subset mode must ignore records for documents outside the selected set.
	subset := exec.Command(binary, "-I", currentRoot, "-output", filepath.Join(root, "subset"), "-type-bindings", manifest, "-corpus-root", currentRoot, "-corpus-version", "current", rivalFile)
	output, err = subset.CombinedOutput()
	require.NoError(t, err, "%s", output)

	// Duplicate occurrences and stale provenance must fail rather than bind.
	parts := strings.SplitN(records.String(), "  - version: current", 3)
	require.Len(t, parts, 3)
	duplicateManifest := filepath.Join(root, "duplicate.yaml")
	require.NoError(t, os.WriteFile(duplicateManifest, []byte(records.String()+"  - version: current"+parts[1]), 0o644))
	duplicate := exec.Command(binary, "-I", currentRoot, "-output", filepath.Join(root, "duplicate"), "-type-bindings", duplicateManifest, "-corpus-root", currentRoot, "-corpus-version", "current", service)
	output, err = duplicate.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(output), "duplicate")
	digest := sha256.Sum256([]byte(current))
	staleManifest := filepath.Join(root, "stale.yaml")
	stale := strings.Replace(records.String(), fmt.Sprintf("%x", digest), strings.Repeat("0", 64), 1)
	require.NoError(t, os.WriteFile(staleManifest, []byte(stale), 0o644))
	staleCommand := exec.Command(binary, "-I", currentRoot, "-output", filepath.Join(root, "stale"), "-type-bindings", staleManifest, "-corpus-root", currentRoot, "-corpus-version", "current", service)
	output, err = staleCommand.CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(output), "source revision mismatch")

	// A stale record outside a subset becomes an error in full-corpus mode.
	extraRecord := "  - version: current" + parts[1]
	extraRecord = strings.Replace(extraRecord, servicePath, "correctionfixture/absent/IService.aidl", 1)
	extraRecord = strings.Replace(extraRecord, "correctionfixture.svc.IService", "correctionfixture.absent.IService", 1)
	fullManifest := filepath.Join(root, "full-with-stale.yaml")
	require.NoError(t, os.WriteFile(fullManifest, []byte(records.String()+extraRecord), 0o644))
	subsetWithStale := exec.Command(binary, "-I", currentRoot, "-output", filepath.Join(root, "subset-with-stale"), "-type-bindings", fullManifest, "-corpus-root", currentRoot, "-corpus-version", "current", rivalFile)
	output, err = subsetWithStale.CombinedOutput()
	require.NoError(t, err, "%s", output)
	full := exec.Command(binary, "-3rdparty", currentRoot, "-output", filepath.Join(root, "full"), "-type-bindings", fullManifest, "-corpus-version", "current")
	output, err = full.CombinedOutput()
	require.Error(t, err, "%s", output)
	require.Contains(t, string(output), "correctionfixture.absent.IService")

	var converted [3]*spec.PackageSpec
	for i, version := range []string{"current", "api35", "changed"} {
		corpusRoot := filepath.Join(root, version)
		out := filepath.Join(root, "spec-"+version)
		cmd := exec.Command(binary, "-I", corpusRoot, "-output", out, "-type-bindings", manifest, "-corpus-root", corpusRoot, "-corpus-version", version,
			filepath.Join(corpusRoot, servicePath),
			filepath.Join(corpusRoot, "correctionfixture/good/AttributionSource.aidl"),
			filepath.Join(corpusRoot, "correctionfixture/rival/AttributionSource.aidl"))
		output, err = cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		converted[i], err = spec.ReadPackageSpec(filepath.Join(out, "correctionfixture/svc/spec.yaml"))
		require.NoError(t, err)
	}
	params, err := annotateVersionParams(converted[1].Interfaces[0].Methods[0], converted[0].Interfaces[0].Methods[0], 35, 36)
	require.NoError(t, err)
	require.Len(t, params, 2)
	require.Equal(t, "correctionfixture.good.AttributionSource", params[0].Type.Binding.Canonical)
	require.Zero(t, params[0].MinAPILevel)
	require.Zero(t, params[0].MaxAPILevel)
	require.Equal(t, "oldOnly", params[1].Name)
	require.Equal(t, 35, params[1].MaxAPILevel)
	changedParams, err := annotateVersionParams(converted[0].Interfaces[0].Methods[0], converted[2].Interfaces[0].Methods[0], 35, 36)
	require.NoError(t, err)
	require.Len(t, changedParams, 2)
	require.Equal(t, "correctionfixture.good.AttributionSource", changedParams[0].Type.Binding.Canonical)
	require.Equal(t, 35, changedParams[0].MaxAPILevel)
	require.Equal(t, "correctionfixture.rival.AttributionSource", changedParams[1].Type.Binding.Canonical)
	require.Equal(t, 36, changedParams[1].MinAPILevel)

	generated := filepath.Join(root, "generated")
	generate := exec.Command("go", "run", "../spec2go", "-specs", filepath.Join(root, "spec-current"), "-output", generated)
	output, err = generate.CombinedOutput()
	require.NoError(t, err, "%s", output)
	cwd, err := os.Getwd()
	require.NoError(t, err)
	repoRoot, err := filepath.Abs(filepath.Join(cwd, "../../.."))
	require.NoError(t, err)
	repoRelative, err := filepath.Rel(root, repoRoot)
	require.NoError(t, err)
	var work strings.Builder
	work.WriteString("go 1.25.0\n\nuse (\n")
	fmt.Fprintf(&work, "\t%s\n", strconv.Quote(filepath.ToSlash(repoRelative)))
	for _, pkg := range []string{"svc", "good", "rival"} {
		dir := filepath.Join(generated, "correctionfixture", pkg)
		module := "module github.com/AndroidGoLab/binder/correctionfixture/" + pkg + "\n\ngo 1.25.0\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(module), 0o644))
		fmt.Fprintf(&work, "\t%s\n", strconv.Quote("./"+filepath.ToSlash(filepath.Join("generated", "correctionfixture", pkg))))
	}
	consumer := filepath.Join(root, "consumer")
	require.NoError(t, os.MkdirAll(consumer, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(consumer, "go.mod"), []byte("module correctionfixture-consumer\n\ngo 1.25.0\n"), 0o644))
	work.WriteString("\t\"./consumer\"\n)\n")
	workfile := filepath.Join(root, "go.work")
	require.NoError(t, os.WriteFile(workfile, []byte(work.String()), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(consumer, "consumer_test.go"), []byte(correctionConsumerSource), 0o644))
	test := exec.Command("go", "test", "./...")
	test.Dir = consumer
	test.Env = append(test.Environ(), "GOWORK="+workfile)
	output, err = test.CombinedOutput()
	require.NoError(t, err, "consumer=%s workfile=%s\n%s", consumer, workfile, output)
}

// correctionConsumerSource tests generated identity and parcel transport.
//
// Example: the corrected target's Value reaches the generated service stub.
const correctionConsumerSource = `package consumer
import (
 "context"
 "testing"
 "github.com/AndroidGoLab/binder/binder"
 "github.com/AndroidGoLab/binder/parcel"
 "github.com/AndroidGoLab/binder/correctionfixture/good"
 "github.com/AndroidGoLab/binder/correctionfixture/svc"
)
var _ interface {
 Send(context.Context, good.AttributionSource) error
 SendList(context.Context, []good.AttributionSource) error
} = (*svc.ServiceProxy)(nil)
type server struct { got good.AttributionSource; list []good.AttributionSource }
func (*server) AsBinder() binder.IBinder { return nil }
func (s *server) Send(_ context.Context, value good.AttributionSource) error { s.got = value; return nil }
func (s *server) SendList(_ context.Context, values []good.AttributionSource) error { s.list = values; return nil }
type local struct { binder.IBinder; receiver binder.TransactionReceiver }
func (*local) ResolveCode(_ context.Context, _ string, method string) (binder.TransactionCode, error) {
 if method == "sendList" { return binder.FirstCallTransaction + 1, nil }
 return binder.FirstCallTransaction, nil
}
func (b *local) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
 code, err := b.ResolveCode(ctx, string(descriptor), string(method))
 return binder.MethodMetadata{Code: code}, err
}
func (*local) Transport() binder.VersionAwareTransport { return nil }
func (b *local) Transact(ctx context.Context, code binder.TransactionCode, _ binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
 data.SetPosition(0)
 return b.receiver.OnTransaction(ctx, code, data)
}
func TestCorrectedProxy(t *testing.T) {
 s := &server{}
 proxy := svc.NewServiceProxy(&local{receiver: &svc.ServiceStub{Impl: s}})
 if err := proxy.Send(context.Background(), good.AttributionSource{Value: 71}); err != nil { t.Fatal(err) }
 if s.got.Value != 71 { t.Fatalf("got %#v", s.got) }
 if err := proxy.SendList(context.Background(), []good.AttributionSource{{Value: 83}}); err != nil { t.Fatal(err) }
 if len(s.list) != 1 || s.list[0].Value != 83 { t.Fatalf("list got %#v", s.list) }
}
`
