package content_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"

	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/android/content/types"
	osTypes "github.com/AndroidGoLab/binder/android/os/types"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// intentExtrasFixture is the wire form of an explicit Intent with extras,
// written line by line as Intent.writeToParcel does for an Intent whose
// type, identifier and package are "" (writeString8("")). extendedFlags
// adds writeInt(mExtendedFlags) after mFlags (android14-qpr3-release on);
// creatorTail adds the null creator-token writeInt(0)
// (android15-qpr2-release on, when preventIntentRedirect() is on).
func intentExtrasFixture(extendedFlags, creatorTail bool) []byte {
	p := parcel.New()
	p.WriteString("com.example.ACTION") // writeString8(mAction)
	p.WriteInt32(0)                     // Uri.writeToParcel(out, null): NULL_TYPE_ID
	p.WriteString("")                   // writeString8(mType)
	p.WriteString("")                   // writeString8(mIdentifier)
	p.WriteInt32(0x20)                  // writeInt(mFlags)
	if extendedFlags {
		p.WriteInt32(0) // writeInt(mExtendedFlags)
	}
	p.WriteString("")                 // writeString8(mPackage)
	p.WriteString16("com.termux.api") // ComponentName.writeToParcel: writeString(pkg)
	p.WriteString16("com.termux.api.TermuxApiReceiver")
	p.WriteInt32(0) // mSourceBounds == null
	p.WriteInt32(0) // mCategories == null
	p.WriteInt32(0) // mSelector == null
	p.WriteInt32(0) // mClipData == null
	p.WriteInt32(0) // writeInt(mContentUserHint)
	// writeBundle(mExtras): BaseBundle.writeToParcelInner length, 'BNDL',
	// count, then String16 key + Parcel.writeValue per entry.
	lengthPos := p.Len()
	p.WriteInt32(0)
	p.WriteInt32(0x4C444E42)
	start := p.Len()
	p.WriteInt32(2)
	p.WriteString16("api_method")
	p.WriteInt32(0) // VAL_STRING
	p.WriteString16("BatteryStatus")
	p.WriteString16("args")
	p.WriteInt32(14) // VAL_STRINGARRAY: writeStringArray
	p.WriteInt32(2)
	p.WriteString16("-a")
	p.WriteString16("b c")
	binary.LittleEndian.PutUint32(p.Data()[lengthPos:], uint32(p.Len()-start))
	p.WriteInt32(0) // mOriginalIntent == null
	if creatorTail {
		p.WriteInt32(0) // mCreatorTokenInfo == null
	}
	return p.Data()
}

// preventIntentRedirect is the aconfig flag gating Intent's creator-token
// slot: Intent.writeToParcel ends with writeInt(0) for a null
// mCreatorTokenInfo when preventIntentRedirect() is on.
const preventIntentRedirect = "aconfig:android.security.prevent_intent_redirect"

// extendedFlags gates mExtendedFlags, parcelled from android14-qpr3 on.
const extendedFlags = "dexfield:android.content.Intent.mExtendedFlags"

// featureSet pins wire features; an absent name is unknown.
type featureSet map[string]bool

func (f featureSet) Feature(name string) (bool, bool) {
	v, ok := f[name]
	return v, ok
}

// flaggedParcel targets an Intent layout with mExtendedFlags and the given
// creator-token flag state.
func flaggedParcel(enabled bool) *parcel.Parcel {
	p := parcel.New()
	p.SetWireFeatures(featureSet{preventIntentRedirect: enabled, extendedFlags: true})
	return p
}

func fixtureExtras(t *testing.T) *osTypes.Bundle {
	t.Helper()
	b := &osTypes.Bundle{}
	a, bc := "-a", "b c"
	b.Put("api_method", parcel.StringValue("BatteryStatus"))
	b.Put("args", parcel.StringArrayValue{&a, &bc})
	return b
}

// TestIntentExtrasWire checks both generated Intent copies against the
// Java layout: extras sit after mContentUserHint, and null source bounds,
// categories, selector, clip data and original intent each write 0.
func TestIntentExtrasWire(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	canonical := content.Intent{Action: "com.example.ACTION", Flags: 0x20, Extras: fixtureExtras(t)}
	canonical.ComponentName.Package = "com.termux.api"
	canonical.ComponentName.Class = "com.termux.api.TermuxApiReceiver"
	split := types.Intent{Action: "com.example.ACTION", Flags: 0x20, Extras: fixtureExtras(t)}
	split.ComponentName.Package = "com.termux.api"
	split.ComponentName.Class = "com.termux.api.TermuxApiReceiver"

	layouts := []struct {
		name     string
		features featureSet
		want     []byte
	}{
		// android14-release = android14-qpr2-release (Pixel 6a AP1A, SDK 34).
		{"android14-qpr2", featureSet{extendedFlags: false, preventIntentRedirect: false}, intentExtrasFixture(false, false)},
		// android14-qpr3-release = android15-release.
		{"android14-qpr3/android15", featureSet{extendedFlags: true, preventIntentRedirect: false}, intentExtrasFixture(true, false)},
		// android15-qpr2-release = android16-release = android16-qpr2-release.
		{"android15-qpr2/android16", featureSet{extendedFlags: true, preventIntentRedirect: true}, intentExtrasFixture(true, true)},
	}
	for name, m := range map[string]parcel.Parcelable{"content": &canonical, "types": &split} {
		for _, l := range layouts {
			p := parcel.New()
			p.SetWireFeatures(l.features)
			require.NoError(t, m.MarshalParcel(ctx, p), "%s %s", name, l.name)
			require.Equal(t, l.want, p.Data(), "%s %s", name, l.name)
		}
		// Either feature unknown makes the layout ambiguous: refuse.
		for _, fs := range []featureSet{{}, {preventIntentRedirect: true}, {extendedFlags: true}} {
			p := parcel.New()
			p.SetWireFeatures(fs)
			require.Error(t, m.MarshalParcel(ctx, p), "%s %v", name, fs)
		}
	}

	// The dexfield gate also guards the read side: unknown refuses, absent
	// skips straight from mFlags to mPackage.
	in := parcel.New()
	in.WriteRawBytes(intentExtrasFixture(false, false))
	in.SetPosition(0)
	require.Error(t, new(content.Intent).UnmarshalParcel(in))
	in.SetPosition(0)
	in.SetWireFeatures(featureSet{extendedFlags: false, preventIntentRedirect: false})
	var back content.Intent
	_ = back.UnmarshalParcel(in) // stops at the unmodeled SourceBounds (v9 follow-up)
	require.Equal(t, int32(0x20), back.Flags)
	require.Equal(t, "com.termux.api", back.ComponentName.Package)
	require.Equal(t, "com.termux.api.TermuxApiReceiver", back.ComponentName.Class)

	// A nil Extras is the -1 null bundle at the same position.
	canonical.Extras = nil
	p := flaggedParcel(false)
	require.NoError(t, canonical.MarshalParcel(ctx, p))
	want := intentExtrasFixture(true, false)
	require.Len(t, p.Data(), len(want)-(bundleLen(t, want))+4)
}

// TestIntentSelectorTail checks that a nested selector Intent writes its own
// creator-token tail: Intent.writeToParcel writes the selector with
// mSelector.writeToParcel, which ends with the same gated writeInt(0).
func TestIntentSelectorTail(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	marshal := func(m parcel.Parcelable, enabled bool) []byte {
		p := flaggedParcel(enabled)
		require.NoError(t, m.MarshalParcel(ctx, p))
		return p.Data()
	}
	selector := &content.Intent{Action: "com.example.SELECTOR"}
	selOn, selOff := marshal(selector, true), marshal(selector, false)
	require.Equal(t, selOff, selOn[:len(selOn)-4])
	require.Equal(t, []byte{0, 0, 0, 0}, selOn[len(selOn)-4:])

	outer := &content.Intent{Action: "com.example.ACTION", Selector: selector}
	on, off := marshal(outer, true), marshal(outer, false)
	// Two tails when enabled: the selector's and the outer Intent's.
	require.Len(t, on, len(off)+8)
	present := []byte{1, 0, 0, 0}
	require.True(t, bytes.Contains(on, append(append([]byte(nil), present...), selOn...)), "selector with its tail")
	require.Equal(t, []byte{0, 0, 0, 0}, on[len(on)-4:])
}

// bundleLen returns the byte size of the extras bundle in the fixture.
func bundleLen(t *testing.T, wire []byte) int {
	t.Helper()
	const magic = 0x4C444E42
	for i := 4; i+4 <= len(wire); i += 4 {
		if binary.LittleEndian.Uint32(wire[i:]) == magic {
			return 8 + int(binary.LittleEndian.Uint32(wire[i-4:]))
		}
	}
	t.Fatal("no bundle magic in fixture")
	return 0
}
