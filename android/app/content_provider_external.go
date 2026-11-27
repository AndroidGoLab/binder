package app

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
)

// GetContentProviderExternalBinder calls getContentProviderExternal and
// returns only the provider binder of the reply's ContentProviderHolder.
//
// TODO: the generated GetContentProviderExternal cannot decode the holder:
// ProviderInfo (ComponentInfo, PackageItemInfo, ApplicationInfo) has no
// codec, so its UnmarshalParcel reads nothing and the binders after it are
// misread. Model that chain, then drop this method for the generated one.
//
// The holder is the last value of the reply: ProviderInfo, then the
// provider binder, the connection binder and two booleans
// (ContentProviderHolder.writeToParcel). The tail is therefore decoded from
// the end, anchored on the parcel's object table, and must end exactly at
// the end of the reply.
func (p *ActivityManagerProxy) GetContentProviderExternalBinder(
	ctx context.Context,
	name string,
	token binder.IBinder,
	tag string,
) (_ binder.IBinder, _err error) {
	const op = DescriptorIActivityManager + "." + MethodIActivityManagerGetContentProviderExternal
	identity := p.Remote.Identity()
	data := parcel.New()
	defer func() {
		if err := data.Recycle(); err != nil {
			binder.ReportParcelRecycleError(ctx, &_err, op, "request", err)
		}
	}()
	caps := binder.ProtocolCapabilitiesFromBinder(p.Remote)
	data.SetTargetAPILevel(caps.APILevel)
	data.SetDisplayInfoWireProfile(caps.DisplayInfoWireProfile)
	data.SetBinderSerializationContext(binder.NewBinderSerializationContext(p.Remote.Transport()))
	data.WriteInterfaceToken(DescriptorIActivityManager)
	data.WriteString16(name)
	data.WriteInt32(identity.UserID)
	if err := binder.WriteBinderToParcel(ctx, data, token, p.Remote.Transport()); err != nil {
		return nil, err
	}
	data.WriteString16(tag)

	code, err := binder.ResolveCode(ctx, p.Remote, DescriptorIActivityManager, MethodIActivityManagerGetContentProviderExternal, TransactionIActivityManagerGetContentProviderExternal)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", op, err)
	}
	reply, err := p.Remote.Transact(ctx, code, 0, data)
	if reply != nil && reply != data {
		defer func() {
			if err := reply.Recycle(); err != nil {
				binder.ReportParcelRecycleError(ctx, &_err, op, "reply", err)
			}
		}()
	}
	if err != nil {
		return nil, err
	}
	reply.SetTargetAPILevel(data.TargetAPILevel())
	if err := binder.ReadStatus(reply); err != nil {
		return nil, err
	}
	handle, err := readContentProviderHolderTail(reply)
	if err != nil {
		return nil, fmt.Errorf("%s(%q): %w", op, name, err)
	}
	return binder.NewProxyBinder(p.Remote.Transport(), identity, handle), nil
}

// readContentProviderHolderTail reads the presence marker of a nullable
// ContentProviderHolder and returns its provider binder handle without
// decoding ProviderInfo.
//
// The provider binder is the last flattened object (null connection, which
// is not flattened) or the second-to-last one (non-null connection). A
// candidate is accepted only when the provider is non-null, the connection
// is a valid binder object, and at least two int32s (noReleaseNeeded,
// mLocal) follow up to the end of the reply in whole int32s. Android 16
// QPR1 appends noReleaseNeededIfUnstable as a third int
// (android16-qpr1-release ContentProviderHolder.java:66-69); later ints are
// ignored.
func readContentProviderHolderTail(reply *parcel.Parcel) (uint32, error) {
	present, err := reply.ReadInt32()
	if err != nil {
		return 0, err
	}
	if present == 0 {
		return 0, fmt.Errorf("no provider")
	}
	start := reply.Position()
	var candidates []int
	for _, off := range reply.Objects() {
		if off >= uint64(start) {
			candidates = append(candidates, int(off))
		}
	}
	for i := len(candidates) - 1; i >= 0 && i >= len(candidates)-2; i-- {
		handle, ok := tryContentProviderHolderTail(reply, candidates[i])
		if ok {
			return handle, nil
		}
	}
	reply.SetPosition(start)
	return 0, fmt.Errorf("holder tail matches no provider binder (%d objects after offset %d)", len(candidates), start)
}

// tryContentProviderHolderTail decodes provider and connection at offset;
// ok reports a non-null remote provider followed by at least two int32s
// that end exactly at the end of the reply.
func tryContentProviderHolderTail(reply *parcel.Parcel, offset int) (handle uint32, ok bool) {
	reply.SetPosition(offset)
	provider, err := reply.ReadBinderReference()
	if err != nil || provider.Kind != parcel.BinderReferenceRemote {
		return 0, false
	}
	if _, err := reply.ReadBinderReference(); err != nil {
		return 0, false
	}
	rest := reply.Len() - reply.Position()
	if rest < 8 || rest%4 != 0 {
		return 0, false
	}
	return provider.Handle, true
}
