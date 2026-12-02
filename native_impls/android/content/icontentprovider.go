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
	// DescriptorIContentProvider names the ContentProviderNative Binder interface.
	//
	// Example: identify a provider's request token without an AIDL declaration.
	DescriptorIContentProvider = "android.content.IContentProvider"
	// TransactionIContentProviderCall is ContentProviderNative's CALL_TRANSACTION.
	//
	// Example: dispatch a provider-specific call with Bundle extras.
	TransactionIContentProviderCall = binder.FirstCallTransaction + 20
)

// ContentProviderProxy calls an android.content.IContentProvider binder.
//
// Example: invoke Call on a provider acquired through ActivityManager.
type ContentProviderProxy struct {
	Remote binder.IBinder
}

// NewContentProviderProxy wraps a provider binder, such as
// ContentProviderHolder.Provider.
//
// Example: prepare a proxy for a provider holder's Binder endpoint.
func NewContentProviderProxy(remote binder.IBinder) *ContentProviderProxy {
	return &ContentProviderProxy{Remote: remote}
}

// AsBinder returns the provider binder.
//
// Example: pass the endpoint back to a Binder-level consumer.
func (p *ContentProviderProxy) AsBinder() binder.IBinder {
	return p.Remote
}

// Call invokes ContentProvider.call(authority, method, arg, extras) and
// returns the provider's reply Bundle, which may be nil.
//
// Wire format (ContentProviderNative.onTransact CALL_TRANSACTION):
// AttributionSource, String authority, String method, String arg,
// Bundle extras; reply: exception header, Bundle.
//
// Example: ask a provider for metadata and inspect its returned Bundle.
func (p *ContentProviderProxy) Call(
	ctx context.Context,
	attributionSource AttributionSourceState,
	authority string,
	method string,
	arg *string,
	extras *os.Bundle,
) (_ *os.Bundle, _err error) {
	data := parcel.New()
	defer // Return request storage and report recycling errors.
	//
	// Example: discard temporary request bytes after the call completes.
	func() {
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
		defer // Release the reply after its decode scope settles.
		//
		// Example: close unread reply descriptors after a rejected Bundle.
		func() {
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
	scope.Commit()
	return result, nil
}
