package content_test

import (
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
// written line by line as Intent.writeToParcel (android16-release) does for
// an Intent whose type, identifier and package are "" (writeString8("")):
func intentExtrasFixture() []byte {
	p := parcel.New()
	p.WriteString("com.example.ACTION") // writeString8(mAction)
	p.WriteInt32(0)                      // Uri.writeToParcel(out, null): NULL_TYPE_ID
	p.WriteString("")                    // writeString8(mType)
	p.WriteString("")                    // writeString8(mIdentifier)
	p.WriteInt32(0x20)                   // writeInt(mFlags)
	p.WriteInt32(0)                      // writeInt(mExtendedFlags)
	p.WriteString("")                    // writeString8(mPackage)
	p.WriteString16("com.termux.api")    // ComponentName.writeToParcel: writeString(pkg)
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
	return p.Data()
}

// preventIntentRedirect is the aconfig flag gating Intent's creator-token
// slot: Intent.writeToParcel ends with writeInt(0) for a null
// mCreatorTokenInfo when preventIntentRedirect() is on.
const preventIntentRedirect = "android.security.prevent_intent_redirect"

type flagSet map[string]bool

func (f flagSet) AconfigFlag(name string) (bool, bool) {
	v, ok := f[name]
	return v, ok
}

func flaggedParcel(enabled bool) *parcel.Parcel {
	p := parcel.New()
	p.SetAconfigFlags(flagSet{preventIntentRedirect: enabled})
	return p
}

func fixtureExtras(t *testing.T) *osTypes.Bundle {
	t.Helper()
	b := &osTypes.Bundle{}
	require.NoError(t, b.Put("api_method", "BatteryStatus"))
	require.NoError(t, b.Put("args", []string{"-a", "b c"}))
	return b
}

// TestIntentExtrasWire checks both generated Intent copies against the
// Java layout: extras sit after mContentUserHint, and null source bounds,
// categories, selector, clip data and original intent each write 0.
func TestIntentExtrasWire(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	wantOff := intentExtrasFixture()
	wantOn := append(append([]byte(nil), wantOff...), 0, 0, 0, 0) // creator token: null

	canonical := content.Intent{Action: "com.example.ACTION", Flags: 0x20, Extras: fixtureExtras(t)}
	canonical.ComponentName.Package = "com.termux.api"
	canonical.ComponentName.Class = "com.termux.api.TermuxApiReceiver"
	split := types.Intent{Action: "com.example.ACTION", Flags: 0x20, Extras: fixtureExtras(t)}
	split.ComponentName.Package = "com.termux.api"
	split.ComponentName.Class = "com.termux.api.TermuxApiReceiver"

	for name, m := range map[string]parcel.Parcelable{"content": &canonical, "types": &split} {
		for enabled, want := range map[bool][]byte{false: wantOff, true: wantOn} {
			p := flaggedParcel(enabled)
			require.NoError(t, m.MarshalParcel(ctx, p), name)
			require.Equal(t, want, p.Data(), "%s flag=%v", name, enabled)
		}
		// Without the device flag state the tail is ambiguous: refuse.
		require.Error(t, m.MarshalParcel(ctx, parcel.New()), name)
	}

	// Intent.UnmarshalParcel still stops at the unmodeled SourceBounds
	// (v9 follow-up), so the read side of the tail is covered by the
	// generator's gated-literal tests, not here.

	// A nil Extras is the -1 null bundle at the same position.
	canonical.Extras = nil
	p := flaggedParcel(false)
	require.NoError(t, canonical.MarshalParcel(ctx, p))
	require.Len(t, p.Data(), len(wantOff)-(bundleLen(t, wantOff))+4)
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
