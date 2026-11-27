package parcel

import (
	"strings"

	"github.com/AndroidGoLab/binder/aconfig"
	"github.com/AndroidGoLab/binder/dexfield"
)

// Wire feature name prefixes understood by Parcel.Feature.
const (
	// FeatureAconfigPrefix names a build-time aconfig flag, e.g.
	// "aconfig:android.security.prevent_intent_redirect".
	FeatureAconfigPrefix = "aconfig:"
	// FeatureDexFieldPrefix names a framework class field whose presence
	// changes a Java wire layout, e.g. "dexfield:android.content.Intent.mExtendedFlags".
	FeatureDexFieldPrefix = "dexfield:"
)

// WireFeatures answers whether a target-side wire feature is enabled.
//
// Example: a test fixture that pins "aconfig:" and "dexfield:" answers.
type WireFeatures interface {
	// Feature reports a named feature's state and whether that state is known.
	Feature(name string) (enabled, known bool)
}

// SetWireFeatures overrides the target's feature answers; nil selects this
// process's own snapshots, which describe the target when running on-device.
func (p *Parcel) SetWireFeatures(features WireFeatures) { p.wireFeatures = features }

// WireFeatures returns the overriding feature answers, or nil.
func (p *Parcel) WireFeatures() WireFeatures { return p.wireFeatures }

// Feature reports a target wire feature.
//
// Without an override, "aconfig:" names consult this process's flag file at
// the parcel's target API level and "dexfield:" names this process's
// framework classes; each snapshot loads on first use. Other names are unknown.
//
// Example: enabled, known := p.Feature("dexfield:android.content.Intent.mExtendedFlags").
func (p *Parcel) Feature(name string) (enabled, known bool) {
	if p.wireFeatures != nil {
		return p.wireFeatures.Feature(name)
	}
	if flag, ok := strings.CutPrefix(name, FeatureAconfigPrefix); ok {
		return aconfig.System().AconfigFlag(flag, p.targetAPILevel)
	}
	if member, ok := strings.CutPrefix(name, FeatureDexFieldPrefix); ok {
		i := strings.LastIndexByte(member, '.')
		if i <= 0 || i == len(member)-1 {
			return false, false
		}
		return dexfield.Has(member[:i], member[i+1:])
	}
	return false, false
}
