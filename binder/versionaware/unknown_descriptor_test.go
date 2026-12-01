package versionaware

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/stretchr/testify/require"
)

// TestResolveCodeUnknownDescriptor separates an interface the device has no
// table for (a HAL: compiled codes apply) from a known interface missing a
// method (a version mismatch: still an error).
func TestResolveCodeUnknownDescriptor(t *testing.T) {
	ctx := context.Background()
	tr := &Transport{
		supplemental: VersionTable{
			"android.app.IFoo": {"doThing": binder.FirstCallTransaction + 3},
		},
	}

	_, err := tr.ResolveMethod(ctx, "android.hardware.power.stats.IPowerStats", "getEnergyMeterInfo")
	require.ErrorIs(t, err, binder.ErrUnknownDescriptor)

	_, err = tr.ResolveMethod(ctx, "android.app.IFoo", "missing")
	require.Error(t, err)
	require.NotErrorIs(t, err, binder.ErrUnknownDescriptor)

	remote := binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1)
	meta, err := binder.ResolveMethodOrCompiled(ctx, remote, "android.hardware.power.stats.IPowerStats", "getEnergyMeterInfo", binder.MethodMetadata{Code: binder.FirstCallTransaction + 4})
	require.NoError(t, err)
	require.Equal(t, binder.FirstCallTransaction+4, meta.Code)

	meta, err = binder.ResolveMethodOrCompiled(ctx, remote, "android.app.IFoo", "doThing", binder.MethodMetadata{Code: binder.FirstCallTransaction + 9})
	require.NoError(t, err)
	require.Equal(t, binder.FirstCallTransaction+3, meta.Code)

	_, err = binder.ResolveMethodOrCompiled(ctx, remote, "android.app.IFoo", "missing", binder.MethodMetadata{Code: binder.FirstCallTransaction + 9})
	require.Error(t, err)
}
