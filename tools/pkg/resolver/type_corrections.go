package resolver

import (
 "crypto/sha256"
 "fmt"
 "os"
 "path/filepath"
 "reflect"
 "sort"
 "strings"

 "github.com/AndroidGoLab/binder/tools/pkg/parser"
 "gopkg.in/yaml.v3"
)

// TypeCorrections contains source-cited corrections for individual occurrences.
//
// Example: a missing import can be corrected for one method parameter only.
type TypeCorrections struct {
 Corrections []TypeCorrection `yaml:"corrections"`
}

// TypeCorrection identifies an occurrence and its source-proven identity.
//
// Example: a versioned method parameter identifies one external type.
type TypeCorrection struct {
 Version string `yaml:"version"`
 Document string `yaml:"document"`
 SourceSHA256 string `yaml:"source_sha256"`
 Owner string `yaml:"owner"`
 Method string `yaml:"method"`
 Parameter *int `yaml:"parameter"`
 Return bool `yaml:"return"`
 Field string `yaml:"field"`
 TypeArgs []int `yaml:"type_args"`
 Expected CorrectionShape `yaml:"expected"`
 Binding parser.TypeBinding `yaml:"binding"`
 Evidence string `yaml:"evidence"`
}

// CorrectionShape describes the complete source shape at a selected type node.
//
// Example: List<Item[]> contains a nested array shape.
type CorrectionShape struct {
 Name string `yaml:"name"`
 Array bool `yaml:"array"`
 FixedSize string `yaml:"fixed_size"`
 TypeArgs []CorrectionShape `yaml:"type_args"`
}

// LoadTypeCorrections loads and validates a source correction manifest.
//
// Example: LoadTypeCorrections("type-bindings.yaml") loads maintained entries.
func LoadTypeCorrections(path string) (*TypeCorrections, error) {
 data, err := os.ReadFile(path)
 if err != nil { return nil, fmt.Errorf("read corrections: %w", err) }
 decoder := yaml.NewDecoder(strings.NewReader(string(data)))
 decoder.KnownFields(true)
 var result TypeCorrections
 if err := decoder.Decode(&result); err != nil { return nil, fmt.Errorf("decode corrections: %w", err) }
 keys := make(map[string]TypeCorrection)
 for i, c := range result.Corrections {
  if c.Version == "" || c.Owner == "" || c.Evidence == "" || c.Expected.Name == "" || len(c.SourceSHA256) != 64 || strings.Trim(c.SourceSHA256, "0123456789abcdef") != "" { return nil, fmt.Errorf("correction %d: missing or invalid provenance/shape", i) }
  if c.Document == "" || filepath.IsAbs(c.Document) || filepath.ToSlash(filepath.Clean(c.Document)) != c.Document || c.Document == ".." || strings.HasPrefix(c.Document, "../") { return nil, fmt.Errorf("correction %d: invalid document %q", i, c.Document) }
  selectors := 0
  if c.Parameter != nil { selectors++; if *c.Parameter < 0 { return nil, fmt.Errorf("correction %d: negative parameter", i) } }
  if c.Return { selectors++ }
  if c.Field != "" { selectors++ }
  if selectors != 1 || ((c.Parameter != nil || c.Return) != (c.Method != "")) { return nil, fmt.Errorf("correction %d: invalid occurrence selector", i) }
  for _, index := range c.TypeArgs { if index < 0 { return nil, fmt.Errorf("correction %d: negative type argument", i) } }
  if err := c.Binding.Validate(); err != nil || c.Binding.Unresolved || c.Binding.Package == "" { return nil, fmt.Errorf("correction %d: invalid target binding", i) }
  key := c.key()
  if previous, ok := keys[key]; ok { return nil, fmt.Errorf("duplicate correction %s: targets %+v and %+v", key, previous.Binding, c.Binding) }
  keys[key] = c
 }
 return &result, nil
}

// key names the exact source occurrence independent of its intended binding.
//
// Example: parameter zero differs from a return occurrence.
func (c TypeCorrection) key() string {
 selector := "field:" + c.Field
 if c.Parameter != nil { selector = fmt.Sprintf("parameter:%d", *c.Parameter) }
 if c.Return { selector = "return" }
 return fmt.Sprintf("%s:%s:%s:%s:%s:%v", c.Version, c.Document, c.Owner, c.Method, selector, c.TypeArgs)
}

// Apply validates and applies corrections for one explicitly selected corpus.
//
// Example: a full current corpus rejects stale current-version entries.
func (cs *TypeCorrections) Apply(r *Resolver, corpusRoot, version string, selectedFiles []string, fullCorpus bool) error {
 root, err := filepath.Abs(corpusRoot)
 if err != nil { return fmt.Errorf("corpus root: %w", err) }
 selected := make(map[string]bool, len(selectedFiles))
 for _, file := range selectedFiles {
  abs, err := filepath.Abs(file); if err != nil { return err }
  rel, err := filepath.Rel(root, abs); if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) { return fmt.Errorf("selected file outside corpus: %s", file) }
  selected[filepath.ToSlash(rel)] = true
 }
 known := false
 for _, c := range cs.Corrections { if c.Version == version { known = true; break } }
 if !known { return fmt.Errorf("unknown correction version %q", version) }
 type update struct { ref *parser.TypeSpecifier; binding parser.TypeBinding }
 var updates []update
 var failures []string
 digests := make(map[string]string)
 occurrences := make(map[*parser.TypeSpecifier]TypeCorrection)
 for _, c := range cs.Corrections {
  if c.Version != version || (!fullCorpus && !selected[c.Document]) { continue }
  ref, err := c.locate(r, root, digests)
  if err != nil { failures = append(failures, fmt.Sprintf("%s: %v", c.key(), err)); continue }
  if previous, ok := occurrences[ref]; ok {
   entries := []string{fmt.Sprintf("%s expected %+v", previous.key(), previous.Binding), fmt.Sprintf("%s expected %+v", c.key(), c.Binding)}
   sort.Strings(entries)
   failures = append(failures, fmt.Sprintf("same occurrence: %s; %s; observed binding %+v", entries[0], entries[1], ref.Binding))
   continue
  }
  occurrences[ref] = c
  if ref.Binding == nil { failures = append(failures, c.key()+": type was not bound"); continue }
  if !ref.Binding.Unresolved && (ref.Binding.Canonical != c.Binding.Canonical || (ref.Binding.Package != "" && (ref.Binding.Package != c.Binding.Package || ref.Binding.Type != c.Binding.Type))) { failures = append(failures, fmt.Sprintf("%s: binding conflict: expected %+v, observed %+v", c.key(), c.Binding, *ref.Binding)); continue }
  updates = append(updates, update{ref, c.Binding})
 }
 if len(failures) > 0 { sort.Strings(failures); return fmt.Errorf("type corrections: %s", strings.Join(failures, "; ")) }
 for _, u := range updates { binding := u.binding; u.ref.Binding = &binding }
 return nil
}

// locate validates provenance, owning declaration and the selected source shape.
//
// Example: a changed method signature invalidates its source digest.
func (c TypeCorrection) locate(r *Resolver, root string, digests map[string]string) (*parser.TypeSpecifier, error) {
 doc := r.DefinitionDocuments[c.Owner]
 if doc == nil || doc.Package == nil { return nil, fmt.Errorf("owner not present") }
 abs, err := filepath.Abs(doc.Package.Pos.Filename); if err != nil { return nil, err }
 rel, err := filepath.Rel(root, abs); if err != nil || filepath.ToSlash(rel) != c.Document { return nil, fmt.Errorf("document mismatch: observed %s", abs) }
 digest, ok := digests[abs]
 if !ok {
  data, err := os.ReadFile(abs); if err != nil { return nil, fmt.Errorf("read source: %w", err) }
  digest = fmt.Sprintf("%x", sha256.Sum256(data))
  digests[abs] = digest
 }
 if digest != c.SourceSHA256 { return nil, fmt.Errorf("source revision mismatch: expected %s observed %s", c.SourceSHA256, digest) }
 def, ok := r.Registry.Lookup(c.Owner); if !ok { return nil, fmt.Errorf("owner not registered") }
 var ref *parser.TypeSpecifier
 matches := 0
 if c.Method != "" {
  d, ok := def.(*parser.InterfaceDecl); if !ok { return nil, fmt.Errorf("owner is not an interface") }
  for _, m := range d.Methods { if m.MethodName != c.Method { continue }; matches++; switch { case c.Return: ref = m.ReturnType; case *c.Parameter < len(m.Params): ref = m.Params[*c.Parameter].Type } }
 } else {
  var fields []*parser.FieldDecl
  switch d := def.(type) { case *parser.ParcelableDecl: fields = d.Fields; case *parser.UnionDecl: fields = d.Fields; default: return nil, fmt.Errorf("owner has no fields") }
  for _, f := range fields { if f.FieldName == c.Field { matches++; ref = f.Type } }
 }
 if matches != 1 || ref == nil { return nil, fmt.Errorf("occurrence missing or ambiguous (matches %d)", matches) }
 actual := correctionShape(ref)
 if !reflect.DeepEqual(actual, c.Expected) { return nil, fmt.Errorf("shape mismatch: expected %+v observed %+v", c.Expected, actual) }
 for _, index := range c.TypeArgs { if index >= len(ref.TypeArgs) { return nil, fmt.Errorf("type argument %d out of range", index) }; ref = ref.TypeArgs[index] }
 return ref, nil
}

// correctionShape projects a parsed type without changing its spelling or structure.
//
// Example: an array retains its fixed dimension.
func correctionShape(ref *parser.TypeSpecifier) CorrectionShape {
 shape := CorrectionShape{Name: ref.Name, Array: ref.IsArray, FixedSize: ref.FixedSize, TypeArgs: make([]CorrectionShape, 0, len(ref.TypeArgs))}
 for _, arg := range ref.TypeArgs { shape.TypeArgs = append(shape.TypeArgs, correctionShape(arg)) }
 return shape
}
