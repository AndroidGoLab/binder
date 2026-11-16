//go:build linux

package main

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
)

// TestUnknownRemoteAPIRejectsVersionProbing verifies unknown is not guessed.
//
// Example: do not probe the host's compiled default for an unknown target.
func TestUnknownRemoteAPIRejectsVersionProbing(t *testing.T) {
	t.Parallel()
	if _, err := probeRemoteVersionTable(context.Background(), nil, 0); err == nil {
		t.Fatal("unknown API was accepted")
	}
	if got := binder.ProtocolCapabilitiesFromBinder(nil); got != (binder.ProtocolCapabilities{}) {
		t.Fatalf("nil endpoint capabilities: %+v", got)
	}
}
