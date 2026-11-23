package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/spec"
	"github.com/stretchr/testify/require"
)

// TestClipDataEnrollmentThroughPersistedSpecs exercises the maintained Java merge and Go converter.
//
// Example: only the clean source enrolled for the exact Intent identity blocks opaque projection.
func TestClipDataEnrollmentThroughPersistedSpecs(t *testing.T) {
	t.Parallel()
	layout := []spec.JavaWireField{{Name: "Id", WriteMethod: "int32"}}
	encoded, err := json.Marshal(layout)
	require.NoError(t, err)
	for _, tc := range []struct {
		enrolled bool
		effect   string
	}{
		{true, ""},
		{false, ""},
		{true, "int unused = 1 / mDivisor;"},
	} {
		root := t.TempDir()
		corpus := filepath.Join(root, "corpus")
		for _, path := range []string{"content/Context.java", "app/SystemServiceRegistry.java"} {
			full := filepath.Join(corpus, "frameworks-base/core/java/android", path)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, nil, 0o644))
		}
		// relative binds the fixture policy to the exact source path.
		//
		// Example: a different Intent.java cannot stand in for this file.
		const relative = "frameworks-base/Intent.java"
		java := []byte("package android.content; class Intent { int mId; int mDivisor; void writeToParcel(Parcel dest, int flags) { " + tc.effect + " dest.writeInt(mId); } }")
		require.NoError(t, os.MkdirAll(filepath.Join(corpus, "frameworks-base"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(corpus, relative), java, 0o644))
		policy := ""
		if tc.enrolled {
			policy = filepath.Join(root, "policy.yaml")
			require.NoError(t, os.WriteFile(policy, []byte(fmt.Sprintf("corpus_version: fixture\nrecords:\n- canonical: android.content.Intent\n  source: %s\n  source_sha256: %x\n  layout_sha256: %x\n", relative, sha256.Sum256(java), sha256.Sum256(encoded))), 0o644))
		}
		specs := filepath.Join(root, "specs")
		require.NoError(t, spec.WritePackageSpec(filepath.Join(specs, "android/content/spec.yaml"), &spec.PackageSpec{AIDLPackage: "android.content", GoPackage: "android/content", Parcelables: []spec.ParcelableSpec{
			{Name: "Intent"},
			{Name: "ClipData", JavaWireFormat: []spec.JavaWireField{{Name: "Items", WriteMethod: "repeated", Elements: []spec.JavaWireField{{Name: "Intent", WriteMethod: "typed_object"}, {Name: "Follower", WriteMethod: "int32"}}}}},
		}}))
		cmd := exec.CommandContext(t.Context(), "go", "run", "-p=1", "../java2spec", "-3rdparty", corpus, "-output", specs, "-codec-confinement", policy, "-corpus-version", "fixture")
		cmd.Env = append(os.Environ(), "GOGC=50")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		persisted, err := spec.ReadPackageSpec(filepath.Join(specs, "android/content/spec.yaml"))
		require.NoError(t, err)
		var intent *spec.ParcelableSpec
		for i := range persisted.Parcelables {
			if persisted.Parcelables[i].Name == "Intent" {
				intent = &persisted.Parcelables[i]
				break
			}
		}
		require.NotNil(t, intent)
		require.Equal(t, layout, intent.JavaWireFormat)
		require.Equal(t, tc.enrolled, intent.ConfinedJavaCodec)
		require.Equal(t, tc.effect == "", len(intent.JavaWireNotes) == 0)
		dir := filepath.Join(root, "gen")
		err = run(specs, dir, "", false, "", 36)
		if tc.enrolled && tc.effect == "" {
			require.ErrorContains(t, err, "repeated field Items element Intent")
			continue
		}
		require.NoError(t, err)
		pkg := filepath.Join(dir, "android/content")
		witness := filepath.Join(pkg, "clip_test.go")
		require.NoError(t, os.WriteFile(witness, []byte(opaqueClipFollowerWitness), 0o644))
		cmd = exec.CommandContext(t.Context(), "go", "test", "-p=1", filepath.Join(pkg, "clipdata.go"), witness)
		cmd.Env = append(os.Environ(), "GOGC=50")
		out, err = cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
}

// opaqueClipFollowerWitness checks independently expected legacy bytes and cursor.
//
// Example: an opaque item Intent consumes just its null marker before the follower.
const opaqueClipFollowerWitness = `package content

import (
	"bytes"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"
)

// TestOpaqueFollower checks both directions with an independently assembled parcel.
//
// Example: a null Intent is followed immediately by the item's payload.
func TestOpaqueFollower(t *testing.T) {
	t.Parallel()
	input := []byte{1, 0, 0, 0, 0, 0, 0, 0, 99, 0, 0, 0}
	p := parcel.FromBytes(input)
	var clip ClipData
	if err := clip.UnmarshalParcel(p); err != nil || p.Position() != len(input) {
		t.Fatalf("decode: %v, offset %d", err, p.Position())
	}
	if len(clip.Items) != 1 || clip.Items[0].Follower != 99 {
		t.Fatalf("unexpected items: %+v", clip.Items)
	}
	b := parcel.New()
	if err := clip.MarshalParcel(t.Context(), b); err != nil || !bytes.Equal(input, b.Data()) {
		t.Fatalf("encode: %v, bytes %x", err, b.Data())
	}
}
`
