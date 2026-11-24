//go:build linux

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPackageInfoDumpParsesVersionToken accepts trailing dumpsys metadata.
//
// Example: versionCode=33 minSdk=30 targetSdk=33 still yields version code 33.
func TestPackageInfoDumpParsesVersionToken(t *testing.T) {
	t.Parallel()

	result := parsePackageInfoDump("com.example.app", "  versionCode=33 minSdk=30 targetSdk=33\n  versionName=13.0 beta\n")
	require.Equal(t, PackageInfoResult{
		PackageName: "com.example.app",
		VersionCode: 33,
		VersionName: "13.0 beta",
	}, result)
}

// TestPackageInfoDumpReportsMalformedVersionToken rejects a recognized invalid field.
//
// Example: versionCode=33junk must not publish 33 as the package's version.
func TestPackageInfoDumpReportsMalformedVersionToken(t *testing.T) {
	t.Parallel()

	for _, token := range []string{"33junk", "2147483648", "", "unknown"} {
		output := "  versionCode=" + token + " minSdk=30 targetSdk=33\n  versionName=13.0\n"
		result := parsePackageInfoDump("com.example.app", output)
		require.Equal(t, "com.example.app", result.PackageName)
		require.NotEmpty(t, result.Error, "malformed versionCode %q", token)
		require.Zero(t, result.VersionCode, "malformed versionCode %q", token)
	}
}

// TestScrollDisplaySizeUsesCompletePhysicalDimensions keeps the physical pair when overrides follow.
//
// Example: the physical 1440x3120 line remains authoritative when wm prints an override too.
func TestScrollDisplaySizeUsesCompletePhysicalDimensions(t *testing.T) {
	t.Parallel()

	for _, output := range []string{
		"Physical size: 1440x3120",
		"Physical size: 1440x3120\nOverride size: 800x1600\n",
	} {
		width, height := parseScrollDisplaySize(output)
		require.Equal(t, 1440, width)
		require.Equal(t, 3120, height)
	}
}

// TestScrollDisplaySizeFallsBackAsAPair disallows mixing parsed and default dimensions.
//
// Example: a truncated 1440x line keeps the whole existing fallback, not 1440x960.
func TestScrollDisplaySizeFallsBackAsAPair(t *testing.T) {
	t.Parallel()

	for _, output := range []string{
		"Physical size: 1440x",
		"Physical size: 1440x0",
		"Physical size: 0x3120",
		"Physical size: -1440x3120",
		"Physical size: 1440x3120junk",
		"Physical size: 1440x999999999999999999999",
		"Physical size: 1440x\nOverride size: 800x1600",
		"Override size: 800x1600",
		"",
	} {
		width, height := parseScrollDisplaySize(output)
		require.Equal(t, 540, width, "wm size output: %q", output)
		require.Equal(t, 960, height, "wm size output: %q", output)
	}
}
