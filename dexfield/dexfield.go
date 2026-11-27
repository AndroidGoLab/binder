// Package dexfield reports whether the device framework declares a Java
// field, for wire formats that changed without an API level bump.
//
// Example: android.content.Intent.mExtendedFlags exists, and is parcelled,
// from android14-qpr3 on, while android14-qpr2 has the same SDK level 34.
package dexfield

import (
	"strings"
	"sync"

	"github.com/AndroidGoLab/binder/binder/versionaware/dex"
)

// FrameworkJAR is the device framework archive searched by Has.
const FrameworkJAR = "/system/framework/framework.jar"

type key struct{ class, field string }

type result struct{ present, known bool }

var (
	mu    sync.Mutex
	cache = map[key]result{}
	// lookup is replaced in tests.
	lookup = func(class, field string) (bool, error) {
		return dex.HasFieldInJAR(FrameworkJAR, class, field)
	}
)

// Has reports whether the framework declares field on class, a Java binary
// name such as "android.content.Intent". known is false when the framework
// archive cannot be read or parsed. Each (class, field) is looked up once
// per process.
func Has(class, field string) (present, known bool) {
	k := key{class, field}
	mu.Lock()
	defer mu.Unlock()
	if r, ok := cache[k]; ok {
		return r.present, r.known
	}
	found, err := lookup(typeDescriptor(class), field)
	r := result{present: found, known: err == nil}
	cache[k] = r
	return r.present, r.known
}

// typeDescriptor turns "a.b.C" into "La/b/C;"; nested classes keep '$'.
func typeDescriptor(class string) string {
	return "L" + strings.ReplaceAll(class, ".", "/") + ";"
}
