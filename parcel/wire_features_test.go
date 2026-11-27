package parcel

import "testing"

type pinned map[string]bool

func (f pinned) Feature(name string) (bool, bool) {
	v, ok := f[name]
	return v, ok
}

// TestFeatureDispatch checks the parcel answers only from the features it
// carries: every name is unknown without them, whatever the host has on disk.
func TestFeatureDispatch(t *testing.T) {
	const flag = FeatureAconfigPrefix + "android.security.prevent_intent_redirect"
	const field = FeatureDexFieldPrefix + "android.content.Intent.mExtendedFlags"

	p := New()
	p.SetWireFeatures(pinned{flag: true, field: false})
	for name, want := range map[string][2]bool{flag: {true, true}, field: {false, true}, "other:x": {false, false}} {
		if e, k := p.Feature(name); e != want[0] || k != want[1] {
			t.Errorf("features %s = (%v, %v), want %v", name, e, k, want)
		}
	}

	p.SetWireFeatures(nil)
	for _, api := range []int{0, 35, 36} {
		p.SetTargetAPILevel(api)
		for _, name := range []string{flag, field} {
			if e, k := p.Feature(name); e || k {
				t.Errorf("no features, API %d: %s = (%v, %v), want unknown", api, name, e, k)
			}
		}
	}

	q := New()
	q.WriteInterfaceToken("android.os.IExample")
	q.SetWireFeatures(pinned{})
	if clone := q.Android10Request(); clone == q || clone.WireFeatures() == nil {
		t.Error("Android 10 request copy dropped the wire features override")
	}
	p.SetWireFeatures(pinned{})
	_ = p.Recycle()
	if p.WireFeatures() != nil {
		t.Error("Recycle kept the wire features override")
	}
}
