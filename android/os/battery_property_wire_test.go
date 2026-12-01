package os

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// batteryValueString is the device-framework field whose presence decides
// whether BatteryProperty carries a string after its long.
const batteryValueString = "dexfield:android.os.BatteryProperty.mValueString"

// batteryFeatures pins wire features; an absent name is unknown.
//
// Example: batteryFeatures{batteryValueString: false} for Android 14.
type batteryFeatures map[string]bool

// Feature answers a pinned feature.
//
// Example: the proxy asks whether mValueString exists on the device.
func (f batteryFeatures) Feature(name string) (bool, bool) {
	v, ok := f[name]
	return v, ok
}

// batteryTransport answers getProperty with a prepared reply and reports
// the target's wire features.
//
// Example: a Pixel 6a (SDK 34) reply without mValueString.
type batteryTransport struct {
	binder.VersionAwareTransport
	features batteryFeatures
	reply    []byte
}

// ProtocolCapabilities reports the pinned features.
//
// Example: the proxy copies them onto its request and reply parcels.
func (t *batteryTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{WireFeatures: t.features}
}

// ResolveCode selects the lone transaction.
//
// Example: getProperty.
func (*batteryTransport) ResolveCode(context.Context, string, string) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}

// ResolveMethodSignature reports no device signature.
//
// Example: the compiled signature is used.
func (*batteryTransport) ResolveMethodSignature(context.Context, string, string) []string {
	return nil
}

// Transact returns the prepared reply.
//
// Example: status, result, presence marker, then the BatteryProperty body.
func (t *batteryTransport) Transact(context.Context, uint32, binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error) {
	return parcel.FromBytes(t.reply), nil
}

// batteryReply builds a getProperty reply carrying value, and valueString
// when withString is set.
func batteryReply(value int64, withString bool, valueString string) []byte {
	p := parcel.New()
	binder.WriteStatus(p, nil)
	p.WriteInt32(0)
	p.WriteInt32(1)
	p.WriteInt64(value)
	if withString {
		p.WriteString(valueString)
	}
	return p.Data()
}

// TestBatteryPropertyValueStringGate decodes BatteryProperty with and
// without mValueString, as the device framework decides: some Android 14
// builds (the Pixel 6a's, SDK 34) lack the field and write only the long,
// so the reply ends after it.
func TestBatteryPropertyValueStringGate(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		features   batteryFeatures
		reply      []byte
		wantString string
	}{
		{"no mValueString", batteryFeatures{batteryValueString: false}, batteryReply(87, false, ""), ""},
		{"mValueString", batteryFeatures{batteryValueString: true}, batteryReply(87, true, "x"), "x"},
	} {
		tr := &batteryTransport{features: tc.features, reply: tc.reply}
		proxy := NewBatteryPropertiesRegistrarProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1))
		status, prop, err := proxy.GetProperty(ctx, 2)
		require.NoError(t, err, tc.name)
		require.Zero(t, status, tc.name)
		require.Equal(t, int64(87), prop.ValueLong, tc.name)
		require.Equal(t, tc.wantString, prop.ValueString, tc.name)
	}

	// Without an answer for the field the layout is unknown: an error, not a guess.
	tr := &batteryTransport{features: batteryFeatures{}, reply: batteryReply(87, false, "")}
	_, _, err := NewBatteryPropertiesRegistrarProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, 1)).GetProperty(ctx, 2)
	require.ErrorContains(t, err, batteryValueString+" state is unknown")
}

func (t *batteryTransport) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code, Signature: t.ResolveMethodSignature(ctx, string(descriptor), string(method))}, nil
}
