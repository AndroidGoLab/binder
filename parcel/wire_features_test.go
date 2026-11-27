package parcel

import "testing"

type pinned map[string]bool

func (f pinned) Feature(name string) (bool, bool) {
	v, ok := f[name]
	return v, ok
}

// TestFeatureDispatch checks the override answers every name, and that
// without one each prefix reaches its process snapshot.
func TestFeatureDispatch(t *testing.T) {
	const flag = FeatureAconfigPrefix + "android.security.prevent_intent_redirect"
	const field = FeatureDexFieldPrefix + "android.content.Intent.mExtendedFlags"

	p := New()
	p.SetWireFeatures(pinned{flag: true, field: false})
	for name, want := range map[string][2]bool{flag: {true, true}, field: {false, true}, "other:x": {false, false}} {
		if e, k := p.Feature(name); e != want[0] || k != want[1] {
			t.Errorf("override %s = (%v, %v), want %v", name, e, k, want)
		}
	}

	// This host has neither /system/etc/aconfig_flags.pb nor framework.jar:
	// a missing flag is disabled below SDK 36 and unknown from it, and the
	// dex field is unknown. Malformed and unprefixed names are unknown.
	p.SetWireFeatures(nil)
	p.SetTargetAPILevel(35)
	if e, k := p.Feature(flag); e || !k {
		t.Errorf("SDK 35 missing flag = (%v, %v), want disabled and known", e, k)
	}
	p.SetTargetAPILevel(36)
	for _, name := range []string{flag, field, FeatureDexFieldPrefix + "Intent", FeatureDexFieldPrefix + "a.", "android.security.prevent_intent_redirect"} {
		if e, k := p.Feature(name); e || k {
			t.Errorf("SDK 36 %s = (%v, %v), want unknown", name, e, k)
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
