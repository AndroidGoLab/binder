package parcel

// Wire feature name prefixes. A feature name is a prefix followed by the
// prefix-specific subject; the target answers it (see WireFeatures).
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
// Example: the local transport's on-device answers, or a remote daemon's.
type WireFeatures interface {
	// Feature reports a named feature's state and whether that state is known.
	//
	// Example: enabled, known := features.Feature("aconfig:android.security.prevent_intent_redirect").
	Feature(name string) (enabled, known bool)
}

// SetWireFeatures sets the target's feature answers; nil means none are known.
//
// Example: proxies copy binder.ProtocolCapabilities.WireFeatures onto requests.
func (p *Parcel) SetWireFeatures(features WireFeatures) { p.wireFeatures = features }

// WireFeatures returns the target's feature answers, or nil.
//
// Example: a reply inherits the request's answers.
func (p *Parcel) WireFeatures() WireFeatures { return p.wireFeatures }

// Feature reports a target wire feature; without answers every feature is unknown.
//
// Example: enabled, known := p.Feature("dexfield:android.content.Intent.mExtendedFlags").
func (p *Parcel) Feature(name string) (enabled, known bool) {
	if p.wireFeatures == nil {
		return false, false
	}
	return p.wireFeatures.Feature(name)
}
