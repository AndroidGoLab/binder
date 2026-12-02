//go:build linux

package main

import (
	"reflect"
	"testing"

	"github.com/AndroidGoLab/binder/interop/gadb/runner"
	"github.com/stretchr/testify/assert"
)

func TestNativeReadAndClearRoutesAreNonConvertible(t *testing.T) {
	t.Parallel()
	for _, pair := range []struct {
		name        string
		read, clear reflect.Type
	}{
		{"managed", reflect.TypeFor[runner.MCPNativeRead](), reflect.TypeFor[runner.MCPNativeClear]()},
		{"attached", reflect.TypeFor[attachedNativeRead](), reflect.TypeFor[attachedNativeClear]()},
	} {
		t.Run(pair.name, func(t *testing.T) {
			t.Parallel()
			assert.False(t, pair.read.ConvertibleTo(pair.clear), "read value converts to clear")
			assert.False(t, pair.clear.ConvertibleTo(pair.read), "clear value converts to read")
			read, clear := reflect.PointerTo(pair.read), reflect.PointerTo(pair.clear)
			assert.False(t, read.ConvertibleTo(clear), "read pointer converts to clear")
			assert.False(t, clear.ConvertibleTo(read), "clear pointer converts to read")
		})
	}
}
