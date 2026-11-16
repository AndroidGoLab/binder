package resolver

import (
 "crypto/sha256"
 "fmt"
 "os"
 "path/filepath"
 "strings"
 "testing"

 "github.com/AndroidGoLab/binder/tools/pkg/parser"
 "github.com/stretchr/testify/require"
)

// TestTypeCorrectionsApply checks occurrence-scoped identity and stale detection.
//
// Example: one unresolved Item is corrected without changing another document.
func TestTypeCorrectionsApply(t *testing.T) {
 t.Parallel()
 root := t.TempDir()
 source := []byte(`package client; interface ITest { void send(in Item value); }`)
 file := filepath.Join(root, "ITest.aidl")
 require.NoError(t, os.WriteFile(file, source, 0600))
 digest := fmt.Sprintf("%x", sha256.Sum256(source))
 record := fmt.Sprintf(`corrections:
- version: current
  document: ITest.aidl
  source_sha256: %s
  owner: client.ITest
  method: send
  parameter: 0
  type_args: []
  expected: {name: Item, array: false, fixed_size: '', type_args: []}
  binding: {canonical: first.Item, package: first, type: Item}
  evidence: fixture declaration
`, digest)
 path := filepath.Join(root, "bindings.yaml")
 require.NoError(t, os.WriteFile(path, []byte(record), 0600))
 corrections, err := LoadTypeCorrections(path)
 require.NoError(t, err)
 r := New([]string{root})
 require.NoError(t, r.ResolveFile(file))
 require.NoError(t, r.BindTypes())
 require.NoError(t, corrections.Apply(r, root, "current", []string{file}, true))
 def, ok := r.Registry.Lookup("client.ITest")
 require.True(t, ok)
 require.Equal(t, "first.Item", def.(*parser.InterfaceDecl).Methods[0].Params[0].Type.Binding.Canonical)
 require.Error(t, corrections.Apply(r, root, "unknown", []string{file}, true))
 require.NoError(t, os.WriteFile(path, []byte(strings.Replace(record, "method: send", "method: missing", 1)), 0600))
 stale, err := LoadTypeCorrections(path)
 require.NoError(t, err)
 require.Error(t, stale.Apply(r, root, "current", []string{file}, true))
 require.NoError(t, stale.Apply(r, root, "current", nil, false))
 require.NoError(t, os.WriteFile(path, []byte(strings.Replace(record, "name: Item", "name: Other", 1)), 0600))
 wrongShape, err := LoadTypeCorrections(path)
 require.NoError(t, err)
 require.ErrorContains(t, wrongShape.Apply(r, root, "current", []string{file}, true), "shape mismatch")
 require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(record, "first", "second")), 0600))
 conflict, err := LoadTypeCorrections(path)
 require.NoError(t, err)
 require.ErrorContains(t, conflict.Apply(r, root, "current", []string{file}, true), "binding conflict")
 require.NoError(t, os.WriteFile(path, []byte(record + strings.TrimPrefix(record[strings.Index(record, "- version:"):], "\n")), 0600))
 _, err = LoadTypeCorrections(path)
 require.ErrorContains(t, err, "duplicate")
 require.NoError(t, os.WriteFile(file, append(source, '\n'), 0600))
 require.ErrorContains(t, corrections.Apply(r, root, "current", []string{file}, true), "source revision mismatch")
}

// TestTypeCorrectionsNestedImportConflict checks nested selection and lexical precedence.
//
// Example: an explicit import must not be replaced by an unrelated correction.
func TestTypeCorrectionsNestedImportConflict(t *testing.T) {
 t.Parallel()
 root := t.TempDir()
 file := filepath.Join(root, "ITest.aidl")
 source := []byte(`package client; import first.Item; interface ITest { void send(in List<Item[]> value); }`)
 require.NoError(t, os.WriteFile(file, source, 0600))
 manifest := fmt.Sprintf(`corrections:
- version: current
  document: ITest.aidl
  source_sha256: %x
  owner: client.ITest
  method: send
  parameter: 0
  type_args: [0]
  expected: {name: List, array: false, fixed_size: '', type_args: [{name: Item, array: true, fixed_size: '', type_args: []}]}
  binding: {canonical: second.Item, package: second, type: Item}
  evidence: fixture declaration
`, sha256.Sum256(source))
 path := filepath.Join(root, "bindings.yaml")
 require.NoError(t, os.WriteFile(path, []byte(manifest), 0600))
 corrections, err := LoadTypeCorrections(path)
 require.NoError(t, err)
 r := New([]string{root})
 r.SetSkipUnresolved(true)
 require.NoError(t, r.ResolveFile(file))
 require.NoError(t, r.BindTypes())
 require.ErrorContains(t, corrections.Apply(r, root, "current", []string{file}, true), "binding conflict")
 def, ok := r.Registry.Lookup("client.ITest")
 require.True(t, ok)
 ref := def.(*parser.InterfaceDecl).Methods[0].Params[0].Type.TypeArgs[0]
 require.Equal(t, "first.Item", ref.Binding.Canonical)
 require.True(t, ref.IsArray)
 r.Registry.RegisterInPackage("client.Alias", "client", def)
 r.DefinitionDocuments["client.Alias"] = r.DefinitionDocuments["client.ITest"]
 aliasRecord := strings.Replace(manifest[strings.Index(manifest, "- version:"):], "owner: client.ITest", "owner: client.Alias", 1)
 require.NoError(t, os.WriteFile(path, []byte(manifest+aliasRecord), 0600))
 duplicate, err := LoadTypeCorrections(path)
 require.NoError(t, err)
 require.ErrorContains(t, duplicate.Apply(r, root, "current", []string{file}, true), "same occurrence")
 wrongAncestor := strings.Replace(manifest, "name: List", "name: Map", 1)
 require.NoError(t, os.WriteFile(path, []byte(wrongAncestor), 0600))
 corrections, err = LoadTypeCorrections(path)
 require.NoError(t, err)
 require.ErrorContains(t, corrections.Apply(r, root, "current", []string{file}, true), "shape mismatch")
}
