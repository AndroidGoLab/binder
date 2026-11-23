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
		require.Equal(t, tc.ready, codegen.CompleteJavaParcelables([]*spec.PackageSpec{{
			AIDLPackage: "android.example", Parcelables: []spec.ParcelableSpec{decl},
		}})["android.example.Value"], tc.body)
	}
}

// TestPinnedDirectJavaValuesRemainComplete proves the origin check on enrolled sources.
//
// Example: Display.Mode keeps both primitive array writes.
func TestPinnedDirectJavaValuesRemainComplete(t *testing.T) {
	t.Parallel()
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
