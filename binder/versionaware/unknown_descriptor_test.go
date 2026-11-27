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
		table: VersionTable{
			"android.app.IFoo": {"doThing": binder.FirstCallTransaction + 3},
		},
		ScannedJARs: map[string]bool{},
	}

	_, err := tr.ResolveCode(ctx, "android.hardware.power.stats.IPowerStats", "getEnergyMeterInfo")
	require.ErrorIs(t, err, binder.ErrUnknownDescriptor)

	_, err = tr.ResolveCode(ctx, "android.app.IFoo", "missing")
	require.Error(t, err)
	require.NotErrorIs(t, err, binder.ErrUnknownDescriptor)

	remote := binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1)
	code, err := binder.ResolveCodeOrCompiled(ctx, remote, "android.hardware.power.stats.IPowerStats", "getEnergyMeterInfo", binder.FirstCallTransaction+4)
	require.NoError(t, err)
	require.Equal(t, binder.FirstCallTransaction+4, code)

	code, err = binder.ResolveCodeOrCompiled(ctx, remote, "android.app.IFoo", "doThing", binder.FirstCallTransaction+9)
	require.NoError(t, err)
	require.Equal(t, binder.FirstCallTransaction+3, code)

	_, err = binder.ResolveCodeOrCompiled(ctx, remote, "android.app.IFoo", "missing", binder.FirstCallTransaction+9)
	require.Error(t, err)
}
