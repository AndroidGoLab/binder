// Package settings reads android.provider.Settings values and observes their
// changes over binder, without the Java runtime or the `settings` shell tool.
//
// Reads go through IActivityManager.getContentProviderExternal("settings")
// and IContentProvider.call(GET_<table>). Change notifications go through
// IContentService.registerContentObserver with a Go-side IContentObserver.
package settings

import (
	"context"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/android/app"
	"github.com/AndroidGoLab/binder/android/content"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// Table is a Settings table name.
type Table string

const (
	TableSystem Table = "system"
	TableSecure Table = "secure"
	TableGlobal Table = "global"
)

const (
	authority                  = "settings"
	descriptorIContentProvider = "android.content.IContentProvider"
	// ContentProviderNative.CALL_TRANSACTION (IContentProvider is hand-written
	// Java, so its codes are not in the version-aware AIDL tables).
	transactionIContentProviderCall = binder.FirstCallTransaction + 20
	contentServiceName              = servicemanager.ServiceName("content")
	observerTargetSDK               = 34
)

// Client reads settings through the settings content provider.
type Client struct {
	am       binder.IBinder
	provider binder.IBinder
	token    *binder.StubBinder
}

type nopReceiver struct{}

func (nopReceiver) Descriptor() string { return "binder.settings.token" }

func (nopReceiver) OnTransaction(context.Context, binder.TransactionCode, *parcel.Parcel) (*parcel.Parcel, error) {
	return nil, nil
}

// NewClient acquires the settings content provider from the activity manager.
// Call Close to release it.
func NewClient(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
) (*Client, error) {
	am, err := sm.GetService(ctx, servicemanager.ActivityService)
	if err != nil {
		return nil, fmt.Errorf("getting activity service: %w", err)
	}
	c := &Client{am: am, token: binder.NewStubBinder(nopReceiver{})}
	c.token.RegisterWithTransport(ctx, am.Transport())

	reply, err := transact(ctx, am, app.DescriptorIActivityManager, app.MethodIActivityManagerGetContentProviderExternal, func(p *parcel.Parcel) error {
		p.WriteString16(authority)
		p.WriteInt32(am.Identity().UserID)
		if err := binder.WriteBinderToParcel(ctx, p, c.token, am.Transport()); err != nil {
			return err
		}
		p.WriteString16("binder-settings")
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("getContentProviderExternal(%q): %w", authority, err)
	}
	defer recycle(reply)
	present, err := reply.ReadInt32()
	if err != nil {
		return nil, err
	}
	if present == 0 {
		return nil, fmt.Errorf("getContentProviderExternal(%q): no provider", authority)
	}
	// ContentProviderHolder = ProviderInfo, provider binder, connection binder,
	// ... ProviderInfo carries no binders, so the first object after the
	// current position is the provider.
	pos := uint64(reply.Position())
	var providerOff = -1
	for _, off := range reply.Objects() {
		if off >= pos && (providerOff < 0 || off < uint64(providerOff)) {
			providerOff = int(off)
		}
	}
	if providerOff < 0 {
		return nil, fmt.Errorf("getContentProviderExternal(%q): holder carries no provider binder", authority)
	}
	reply.SetPosition(providerOff)
	c.provider, err = binder.ReadBinderFromParcel(reply, am.Transport(), am.Identity())
	if err != nil {
		return nil, fmt.Errorf("reading provider binder: %w", err)
	}
	if c.provider == nil {
		return nil, fmt.Errorf("getContentProviderExternal(%q): null provider", authority)
	}
	return c, nil
}

// Close releases the external provider reference.
func (c *Client) Close(ctx context.Context) error {
	reply, err := transact(ctx, c.am, app.DescriptorIActivityManager, app.MethodIActivityManagerRemoveContentProviderExternal, func(p *parcel.Parcel) error {
		p.WriteString16(authority)
		return binder.WriteBinderToParcel(ctx, p, c.token, c.am.Transport())
	})
	if err != nil {
		return fmt.Errorf("removeContentProviderExternal: %w", err)
	}
	recycle(reply)
	return nil
}

// Get returns the value of the named setting; ok is false when it is unset.
func (c *Client) Get(
	ctx context.Context,
	table Table,
	name string,
) (value string, ok bool, err error) {
	p := parcel.New()
	defer recycle(p)
	caps := binder.ProtocolCapabilitiesFromBinder(c.provider)
	p.SetTargetAPILevel(caps.APILevel)
	p.SetBinderSerializationContext(binder.NewBinderSerializationContext(c.provider.Transport()))
	p.WriteInterfaceToken(descriptorIContentProvider)
	attr := content.AttributionSourceState{
		Pid:         int32(os.Getpid()),
		Uid:         int32(os.Getuid()),
		PackageName: callingPackage(),
		Next:        []content.AttributionSourceState{},
	}
	if err := attr.MarshalParcel(ctx, p); err != nil {
		return "", false, err
	}
	p.WriteString16(authority)
	p.WriteString16("GET_" + string(table))
	p.WriteString16(name)
	p.WriteInt32(-1) // null extras Bundle

	reply, err := c.provider.Transact(ctx, transactionIContentProviderCall, 0, p)
	if err != nil {
		return "", false, fmt.Errorf("IContentProvider.call(GET_%s, %q): %w", table, name, err)
	}
	defer recycle(reply)
	if err := binder.ReadStatus(reply); err != nil {
		return "", false, fmt.Errorf("IContentProvider.call(GET_%s, %q): %w", table, name, err)
	}
	bundle, err := ReadBundle(reply)
	if err != nil {
		return "", false, fmt.Errorf("decoding reply bundle: %w", err)
	}
	v, ok := bundle["value"].(string)
	return v, ok, nil
}

func callingPackage() string {
	switch os.Getuid() {
	case 0:
		return "root"
	case 2000:
		return "com.android.shell"
	default:
		return ""
	}
}

// transact sends an AIDL call resolved by method name and returns the reply
// positioned after the status header.
func transact(
	ctx context.Context,
	remote binder.IBinder,
	descriptor string,
	method string,
	write func(*parcel.Parcel) error,
) (*parcel.Parcel, error) {
	p := parcel.New()
	defer recycle(p)
	caps := binder.ProtocolCapabilitiesFromBinder(remote)
	p.SetTargetAPILevel(caps.APILevel)
	p.SetBinderSerializationContext(binder.NewBinderSerializationContext(remote.Transport()))
	p.WriteInterfaceToken(descriptor)
	if err := write(p); err != nil {
		return nil, err
	}
	code, err := remote.ResolveCode(ctx, descriptor, method)
	if err != nil {
		return nil, fmt.Errorf("resolving %s.%s: %w", descriptor, method, err)
	}
	reply, err := remote.Transact(ctx, code, 0, p)
	if err != nil {
		return nil, err
	}
	reply.SetTargetAPILevel(p.TargetAPILevel())
	reply.SetBinderSerializationContext(p.BinderSerializationContext())
	if err := binder.ReadStatus(reply); err != nil {
		recycle(reply)
		return nil, err
	}
	return reply, nil
}

func recycle(p *parcel.Parcel) {
	if p != nil {
		_ = p.Recycle()
	}
}
