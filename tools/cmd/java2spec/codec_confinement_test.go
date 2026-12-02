package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/tools/pkg/codegen"
	"github.com/AndroidGoLab/binder/tools/pkg/parcelspec"
	"github.com/AndroidGoLab/binder/tools/pkg/spec"
)

// TestCodecConfinementRequiresExactSourceAndLayout rejects stale guard records.
//
// Example: identical Go fields from a different Java source cannot activate confinement.
func TestCodecConfinementRequiresExactSourceAndLayout(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := "framework/src/Network.java"
	winner := javaWireSource{
		Path: filepath.Join(root, path), Digest: sha256.Sum256([]byte("source")),
		Fields: []spec.JavaWireField{{Name: "NetId", WriteMethod: "int32"}},
		Notes:  []string{"uncertain call"},
	}
	layout, err := json.Marshal(winner.Fields)
	require.NoError(t, err)
	record := codecSourceRecord{
		Canonical: "android.net.Network", Source: path,
		SourceSHA256: fmt.Sprintf("%x", winner.Digest), LayoutSHA256: fmt.Sprintf("%x", sha256.Sum256(layout)),
	}
	var target spec.ParcelableSpec
	require.NoError(t, applyCodecConfinement(root, record, winner, &target))
	require.True(t, target.ConfinedJavaCodec)
	require.Equal(t, winner.Notes, target.JavaWireNotes)

	winner.Fields[0].WriteMethod = "int64"
	target = spec.ParcelableSpec{}
	require.Error(t, applyCodecConfinement(root, record, winner, &target))
	require.False(t, target.ConfinedJavaCodec)

	winner.Fields[0].WriteMethod = "int32"
	winner.Path = filepath.Join(root, "test/Network.java")
	require.Error(t, applyCodecConfinement(root, record, winner, &target))
	require.False(t, target.ConfinedJavaCodec)
}

// TestExactJavaWirePolicyStaysInSelectedOwner exercises publication selection.
//
// Example: two classes in one verified source retain different projection modes.
func TestExactJavaWirePolicyStaysInSelectedOwner(t *testing.T) {
	t.Parallel()
	const path = "Selected.java"
	const source = `package fixture;
import android.os.Parcel;
class Body {
  int id;
  void writeToParcel(Parcel p, int flags) { p.writeInt(id); }
}
class Selected {
  Body child;
  String[] names;
  void writeToParcel(Parcel p, int flags) {
    p.writeTypedObject(child, flags);
    p.writeString8Array(names);
  }
}
class Neighbor {
  Body child;
  String[] names;
  void writeToParcel(Parcel p, int flags) {
    p.writeTypedObject(child, flags);
    p.writeString8Array(names);
  }
}`
	wantExact := []spec.JavaWireField{
		{Name: "Child", WriteMethod: "typed_object", Binding: &spec.JavaWireBinding{Declaration: "fixture.Body", Writer: "fixture.Body"}},
		{Name: "Names", WriteMethod: "string8_array"},
	}
	wantLegacy := []spec.JavaWireField{
		{Name: "Child", WriteMethod: "typed_object"},
		{Name: "Names", WriteMethod: "opaque"},
	}
	layout, err := json.Marshal(wantExact)
	require.NoError(t, err)
	record := codecSourceRecord{
		Canonical: "fixture.Selected", Source: path, ExactWire: true,
		SourceSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source))),
		LayoutSHA256: fmt.Sprintf("%x", sha256.Sum256(layout)),
	}
	for _, trial := range []struct {
		name, path, source, layoutSHA, wantError string
	}{
		{name: "verified", path: path, source: source, layoutSHA: record.LayoutSHA256},
		{name: "source drift", path: path, source: source + "\n", layoutSHA: record.LayoutSHA256, wantError: "source or digest is stale"},
		{name: "other source", path: "Other.java", source: source, layoutSHA: record.LayoutSHA256, wantError: "source or digest is stale"},
		{name: "layout drift", path: path, source: source, wantError: "selected layout digest is stale"},
	} {
		t.Run(trial.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, trial.path), []byte(trial.source), 0o600))
			pkg := &spec.PackageSpec{AIDLPackage: "fixture", Parcelables: []spec.ParcelableSpec{{Name: "Selected"}, {Name: "Neighbor"}}}
			pkg.Parcelables[0].JavaWireFormat = []spec.JavaWireField{
				{Name: "LegacyCount", WriteMethod: "int32"},
				{Name: "LegacyFirst", WriteMethod: "opaque"},
				{Name: "LegacySecond", WriteMethod: "opaque"},
			}
			candidate := record
			candidate.LayoutSHA256 = trial.layoutSHA
			err := mergeJavaWireFormats(root, map[string]*spec.PackageSpec{"fixture": pkg}, map[string]codecSourceRecord{candidate.Canonical: candidate})
			if trial.wantError != "" {
				require.ErrorContains(t, err, trial.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, wantExact, pkg.Parcelables[0].JavaWireFormat)
			require.Equal(t, wantLegacy, pkg.Parcelables[1].JavaWireFormat)
			require.False(t, pkg.Parcelables[0].ConfinedJavaCodec)
			require.False(t, pkg.Parcelables[0].JavaNominalOnly)
		})
	}
}

func TestPolicyFreeJavaMergePreservesExistingProjection(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const source = `package fixture;
class Projected {
  int id;
  void writeToParcel(Parcel p, int flags) { p.writeInt(id); }
}
class Fresh {
  int id;
  void writeToParcel(Parcel p, int flags) { p.writeInt(id); }
}`
	require.NoError(t, os.WriteFile(filepath.Join(root, "Fixtures.java"), []byte(source), 0o600))
	saved := spec.ParcelableSpec{
		Name:           "Projected",
		JavaWireFormat: []spec.JavaWireField{{Name: "Id", WriteMethod: "int32", Binding: &spec.JavaWireBinding{Declaration: "fixture.Owner"}}},
		JavaWireNotes:  []string{"reviewed projection"},
	}
	pkg := &spec.PackageSpec{AIDLPackage: "fixture", Parcelables: []spec.ParcelableSpec{saved, {Name: "Fresh"}}}
	require.NoError(t, mergeJavaWireFormats(root, map[string]*spec.PackageSpec{"fixture": pkg}, nil))
	require.Equal(t, saved, pkg.Parcelables[0])
	require.Equal(t, []spec.JavaWireField{{Name: "Id", WriteMethod: "int32"}}, pkg.Parcelables[1].JavaWireFormat)
}

// TestOriginalJavaEffectsBlockCodecEnrollment checks effects before projection.
//
// Example: fetch(dest).mId still projects a field but cannot prove its wire codec.
func TestOriginalJavaEffectsBlockCodecEnrollment(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		body  string
		field string
		ready bool
	}{
		{"dest.writeInt(mId);", "Id", true},
		{"int ignored = helper(dest); dest.writeInt(mId);", "Id", false},
		{"final int header = 7; dest.writeInt(header);", "Header", false},
		{"int unused = 1 / mDivisor; dest.writeInt(mId);", "Id", false},
		{"other.writeInt(mId);", "Id", false},
		{"dest.writeInt(fetch(dest).mId);", "Id", false},
		{"try { dest.writeInt(mId); } finally { helper(dest); }", "Id", false},
		{"synchronized (monitor(dest)) { dest.writeInt(mId); }", "Id", false},
		{"dest.writeInt(010);", "010", false},
		{"dest.writeInt(-7);", "-7", true},
		{"dest.writeInt(2147483648);", "2147483648", false},
	} {
		source := "package android.example; class Value { int mId; int mDivisor; Parcel other; void writeToParcel(Parcel dest, int flags) { " + tc.body + " } }"
		layouts := parcelspec.NewJavaExtractor().ExtractSpecsWithNotes(source)
		require.Len(t, layouts, 1, tc.body)
		require.Len(t, layouts[0].Fields, 1, tc.body)
		require.Equal(t, tc.field, layouts[0].Fields[0].Name, tc.body)
		require.Equal(t, "int32", layouts[0].Fields[0].Type, tc.body)
		decl := spec.ParcelableSpec{
			Name: "Value", ConfinedJavaCodec: true,
			JavaWireFormat: convertFieldSpecs(layouts[0].Fields),
			JavaWireNotes:  layouts[0].Notes,
		}
		packages := []*spec.PackageSpec{{AIDLPackage: "android.example", Parcelables: []spec.ParcelableSpec{decl}}}
		require.Equal(t, tc.ready, codegen.CompleteJavaParcelables(packages)["android.example.Value"], tc.body)
		require.Equal(t, !tc.ready, codegen.IncompleteParcelables(packages, codegen.NativeScannerInputs{})["android.example.Value"], tc.body)
	}
}

// TestPinnedDirectJavaValuesRemainComplete proves the origin check on enrolled sources.
//
// Example: Display.Mode keeps both primitive array writes.
func TestPinnedDirectJavaValuesRemainComplete(t *testing.T) {
	t.Parallel()
	// root is the pinned checkout location used by maintained Java generation.
	//
	// Example: Network resolves under the connectivity module.
	const root = "../../pkg/3rdparty"
	for _, tc := range []struct {
		pkg, name, path string
		arrays          int
	}{
		{"android.net", "Network", "packages-modules-connectivity/framework/src/android/net/Network.java", 0},
		{"android.net.wifi.nl80211", "DeviceWiphyCapabilities", "frameworks-base/wifi/java/src/android/net/wifi/nl80211/DeviceWiphyCapabilities.java", 0},
		{"android.view", "Display.Mode", "frameworks-base/core/java/android/view/Display.java", 2},
	} {
		source, err := os.ReadFile(filepath.Join(root, tc.path))
		require.NoError(t, err)
		var found bool
		for _, layout := range parcelspec.NewJavaExtractor().ExtractSpecsWithNotes(string(source)) {
			if layout.Type != tc.name {
				continue
			}
			found = true
			wire := convertFieldSpecs(layout.Fields)
			pkg := &spec.PackageSpec{AIDLPackage: tc.pkg, Parcelables: []spec.ParcelableSpec{{
				Name: tc.name, ConfinedJavaCodec: true, JavaWireFormat: wire, JavaWireNotes: layout.Notes,
			}}}
			require.True(t, codegen.CompleteJavaParcelables([]*spec.PackageSpec{pkg})[tc.pkg+"."+tc.name], "%s: %v", tc.name, layout.Notes)
			var arrays int
			for _, field := range wire {
				if field.WriteMethod == "int_array" || field.WriteMethod == "float_array" {
					arrays++
				}
			}
			require.Equal(t, tc.arrays, arrays, tc.name)
		}
		require.True(t, found, tc.name)
	}
}

// TestJavaHelperCannotProveEntrypoint verifies the production winner and readiness independently.
//
// Example: the wider helper still supplies legacy fields but cannot hide its dirty caller.
func TestJavaHelperCannotProveEntrypoint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		writer string
		ready  bool
	}{
		{"void writeToParcel(Parcel dest, int flags) { dest.writeInt(mId); dest.writeInt(mOther); }", true},
		{"void writeToParcel(Parcel dest, int flags) { int unused = 1 / mDivisor; dest.writeInt(mId); writeToParcelImpl(dest, flags); } void writeToParcelImpl(Parcel dest, int flags) { dest.writeInt(mId); dest.writeInt(mOther); }", false},
	} {
		root := t.TempDir()
		path := "Value.java"
		body := []byte("package android.example; class Value { int mId, mOther, mDivisor; " + tc.writer + " }")
		require.NoError(t, os.WriteFile(filepath.Join(root, path), body, 0o644))
		wire := []spec.JavaWireField{{Name: "Id", WriteMethod: "int32"}, {Name: "Other", WriteMethod: "int32"}}
		encoded, err := json.Marshal(wire)
		require.NoError(t, err)
		identity := "android.example.Value"
		pkg := &spec.PackageSpec{AIDLPackage: "android.example", Parcelables: []spec.ParcelableSpec{{Name: "Value"}}}
		require.NoError(t, mergeJavaWireFormats(root, map[string]*spec.PackageSpec{"android/example": pkg}, map[string]codecSourceRecord{
			identity: {Canonical: identity, Source: path, SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(body)), LayoutSHA256: fmt.Sprintf("%x", sha256.Sum256(encoded))},
		}))
		require.Equal(t, wire, pkg.Parcelables[0].JavaWireFormat)
		require.True(t, pkg.Parcelables[0].ConfinedJavaCodec)
		require.Equal(t, tc.ready, codegen.CompleteJavaParcelables([]*spec.PackageSpec{pkg})[identity])
		require.Equal(t, !tc.ready, codegen.IncompleteParcelables([]*spec.PackageSpec{pkg}, codegen.NativeScannerInputs{})[identity])
	}
}
