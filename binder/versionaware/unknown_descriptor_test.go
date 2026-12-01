package versionaware

import (
	"context"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/android/hardware/power/stats"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// TestResolveCodeUnknownDescriptor separates an interface the device has no
// table for (a HAL: compiled codes apply) from a known interface missing a
// method (a version mismatch: still an error).
func TestResolveCodeUnknownDescriptor(t *testing.T) {
	ctx := context.Background()
	tr := &Transport{
		sourceDirectories: []string{t.TempDir()},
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

type compiledFallbackWitness struct {
	binder.IBinder
	resolver *Transport
	sends    int
}

func (w *compiledFallbackWitness) ResolveMethod(ctx context.Context, d binder.Descriptor, m binder.MethodName) (binder.MethodMetadata, error) {
	return w.resolver.ResolveMethod(ctx, d, m)
}

func (*compiledFallbackWitness) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{}
}

var errFallbackWitnessSent = errors.New("fixture observed compiled fallback")

func (w *compiledFallbackWitness) Transact(_ context.Context, _ binder.TransactionCode, _ binder.TransactionFlags, _ *parcel.Parcel) (*parcel.Parcel, error) {
	w.sends++
	return nil, errFallbackWitnessSent
}

func TestFrozenHALRequiresAuthoritativeAbsence(t *testing.T) {
	w := &compiledFallbackWitness{resolver: &Transport{sourceDirectories: []string{}}}
	_, err := stats.NewPowerStatsProxy(w).GetEnergyMeterInfo(t.Context())
	require.ErrorAs(t, err, new(binder.MethodResolutionError))
	require.NotErrorIs(t, err, binder.ErrUnknownDescriptor)
	require.Zero(t, w.sends)
	w.resolver = &Transport{sourceDirectories: []string{t.TempDir()}}
	_, err = stats.NewPowerStatsProxy(w).GetEnergyMeterInfo(t.Context())
	require.ErrorIs(t, err, errFallbackWitnessSent)
	require.Equal(t, 1, w.sends)
}
