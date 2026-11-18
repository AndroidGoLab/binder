package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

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
