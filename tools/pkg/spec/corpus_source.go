package spec

import (
	"path/filepath"
	"strings"
)

// ProductionSource reports whether an AOSP corpus path belongs in discovery.
//
// Example: Connectivity framework sources are admitted, but its CTS tests are not.
func ProductionSource(relative string) bool {
	parts := strings.SplitN(filepath.ToSlash(relative), "/", 2)
	if len(parts) < 2 {
		return true
	}
	var roots []string
	switch parts[0] {
	case "packages-modules-connectivity":
		roots = []string{"framework/src", "framework/aidl-export", "framework-t/src"}
	case "packages-modules-media":
		roots = []string{"apex/aidl/stable", "apex/aidl/private", "apex/framework/java/android/media"}
	case "system-vold":
		roots = []string{"binder"}
	case "system-gsid":
		roots = []string{"aidl"}
	default:
		return true
	}
	for _, root := range roots {
		if parts[1] == root || strings.HasPrefix(parts[1], root+"/") || strings.HasPrefix(root, parts[1]+"/") {
			return true
		}
	}
	return false
}
