package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AndroidGoLab/binder/tools/pkg/parcelspec"
	"gopkg.in/yaml.v3"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

// codecConfinement records source identities in one pinned corpus.
//
// Example: a policy for the current corpus cannot silently apply to another revision.
type codecConfinement struct {
	CorpusVersion string              `yaml:"corpus_version"`
	Records       []codecSourceRecord `yaml:"records"`
}

// codecSourceRecord guards the exact source and projected layout of a canonical parcelable.
//
// Example: an extraction change to Network fails until its record is reviewed.
type codecSourceRecord struct {
	Canonical    string                      `yaml:"canonical"`
	Source       string                      `yaml:"source"`
	SourceSHA256 string                      `yaml:"source_sha256"`
	LayoutSHA256 string                      `yaml:"layout_sha256"`
	BodyPackage  string                      `yaml:"body_package,omitempty"`
	BodyWriter   parcelspec.JavaParcelWriter `yaml:"body_writer_arity,omitempty"`
	ExactWire    bool                        `yaml:"exact_wire,omitempty"`
	NominalOnly  bool                        `yaml:"nominal_only,omitempty"`
}

// loadCodecConfinement validates the policy's declared corpus and unique identities.
//
// Example: duplicate records for one canonical type are rejected before extraction.
func loadCodecConfinement(
	path string,
	version string,
) (map[string]codecSourceRecord, error) {
	records := make(map[string]codecSourceRecord)
	if path == "" {
		return records, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	var policy codecConfinement
	if err := decoder.Decode(&policy); err != nil {
		return nil, err
	}
	if version == "" || policy.CorpusVersion != version {
		return nil, fmt.Errorf("codec confinement corpus %q does not match %q", policy.CorpusVersion, version)
	}
	for _, record := range policy.Records {
		if record.Canonical == "" || !filepath.IsLocal(record.Source) || record.Source == "." || records[record.Canonical].Canonical != "" {
			return nil, fmt.Errorf("invalid or duplicate codec record for %q", record.Canonical)
		}
		if (record.BodyPackage != "" && !record.ExactWire) ||
			(record.NominalOnly && (!record.ExactWire || record.BodyPackage != "")) {
			return nil, fmt.Errorf("invalid exact Java codec disposition for %s", record.Canonical)
		}
		records[record.Canonical] = record
	}
	return records, nil
}

// applyCodecConfinement verifies source and wire identity against the selected candidate.
//
// Example: a source with the same fields but different source bytes is still stale.
func applyCodecConfinement(
	root string,
	record codecSourceRecord,
	winner javaWireSource,
	target *spec.ParcelableSpec,
) error {
	path, err := filepath.Rel(root, winner.Path)
	if err != nil {
		return fmt.Errorf("codec %s source path: %w", record.Canonical, err)
	}
	if filepath.ToSlash(path) != record.Source || hex.EncodeToString(winner.Digest[:]) != record.SourceSHA256 {
		return fmt.Errorf("codec %s selected source or digest is stale: %s", record.Canonical, path)
	}
	layout, err := json.Marshal(winner.Fields)
	if err != nil {
		return fmt.Errorf("codec %s layout identity: %w", record.Canonical, err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(layout)) != record.LayoutSHA256 {
		return fmt.Errorf("codec %s selected layout digest is stale", record.Canonical)
	}
	target.JavaBodyOnly = record.BodyPackage != ""
	target.JavaNominalOnly = record.NominalOnly
	target.ConfinedJavaCodec = !record.ExactWire || record.NominalOnly
	target.JavaWireNotes = winner.Notes
	return nil
}
