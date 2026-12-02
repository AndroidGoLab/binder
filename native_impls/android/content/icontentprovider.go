package content

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/android/os"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// IContentProvider is hand-written Java (ContentProviderNative), so it has no
// AIDL spec and its transaction codes are not in the version-aware tables.
const (
	DescriptorIContentProvider = "android.content.IContentProvider"
	// TransactionIContentProviderCall is IContentProvider.CALL_TRANSACTION.
	TransactionIContentProviderCall = binder.FirstCallTransaction + 20
)

// ContentProviderProxy calls an android.content.IContentProvider binder.
type ContentProviderProxy struct {
	Remote binder.IBinder
}

// NewContentProviderProxy wraps a provider binder, such as
// ContentProviderHolder.Provider.
func NewContentProviderProxy(remote binder.IBinder) *ContentProviderProxy {
	return &ContentProviderProxy{Remote: remote}
}

// AsBinder returns the provider binder.
func (p *ContentProviderProxy) AsBinder() binder.IBinder {
	return p.Remote
}

// Call invokes ContentProvider.call(authority, method, arg, extras) and
// returns the provider's reply Bundle, which may be nil.
//
// Wire format (ContentProviderNative.onTransact CALL_TRANSACTION):
// AttributionSource, String authority, String method, String arg,
// Bundle extras; reply: exception header, Bundle.
func (p *ContentProviderProxy) Call(
	ctx context.Context,
	attributionSource AttributionSourceState,
	authority string,
	method string,
	arg *string,
	extras *os.Bundle,
) (_ *os.Bundle, _err error) {
	data := parcel.New()
	defer func() {
		if err := data.Recycle(); err != nil {
			binder.ReportParcelRecycleError(ctx, &_err, DescriptorIContentProvider+".call", "request", err)
		}
	}()
	data.SetTargetAPILevel(binder.ProtocolCapabilitiesFromBinder(p.Remote).APILevel)
	data.SetBinderSerializationContext(binder.NewBinderSerializationContext(p.Remote.Transport()))
	data.WriteInterfaceToken(DescriptorIContentProvider)
	if err := attributionSource.MarshalParcel(ctx, data); err != nil {
		return nil, fmt.Errorf("writing attribution source: %w", err)
	}
	data.WriteString16(authority)
	data.WriteString16(method)
	data.WriteNullableString16(arg)
	if err := data.WriteBaseBundle(ctx, extras); err != nil {
		return nil, fmt.Errorf("writing extras: %w", err)
	}

	reply, err := p.Remote.Transact(ctx, TransactionIContentProviderCall, 0, data)
	if reply != nil && reply != data {
		defer func() {
			if err := reply.Recycle(); err != nil {
				binder.ReportParcelRecycleError(ctx, &_err, DescriptorIContentProvider+".call", "reply", err)
			}
		}()
	}
	if err != nil {
		return nil, fmt.Errorf("IContentProvider.call(%q): %w", method, err)
	}
	if reply == nil || reply == data {
		return nil, fmt.Errorf("IContentProvider.call(%q): missing distinct reply", method)
	}
	if err := binder.ReadStatus(reply); err != nil {
		return nil, fmt.Errorf("IContentProvider.call(%q): %w", method, err)
	}
	scope := reply.BeginTypedFDDecode()
	defer scope.Finish(&_err)
	result, err := reply.ReadBaseBundle()
	if err != nil {
		return nil, fmt.Errorf("IContentProvider.call(%q): decoding reply bundle: %w", method, err)
	}
	return result, nil
}
