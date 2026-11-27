// Package settings reads android.provider.Settings values over binder,
// without the Java runtime or the `settings` shell tool.
//
// Reads go through IActivityManager.getContentProviderExternal("settings")
// and IContentProvider.call(GET_<table>). getContentProviderExternal needs
// ACCESS_CONTENT_PROVIDERS_EXTERNALLY, which the shell (uid 2000) and root
// callers have; app processes read settings through ContentResolver.
package settings

import (
	"context"
	"errors"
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
	authority = "settings"
	clientTag = "binder-settings"
)

// Client reads settings through the settings content provider.
type Client struct {
	am       *app.ActivityManagerProxy
	provider *content.ContentProviderProxy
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
	amBinder, err := sm.GetService(ctx, servicemanager.ActivityService)
	if err != nil {
		return nil, fmt.Errorf("getting activity service: %w", err)
	}
	token := binder.NewStubBinder(nopReceiver{})
	token.RegisterWithTransport(ctx, amBinder.Transport())
	am := app.NewActivityManagerProxy(amBinder)

	provider, err := am.GetContentProviderExternalBinder(ctx, authority, token, clientTag)
	if err != nil {
		return nil, errors.Join(err, token.Release(ctx))
	}
	return &Client{
		am:       am,
		provider: content.NewContentProviderProxy(provider),
		token:    token,
	}, nil
}

// Close releases the external provider reference and the client token.
func (c *Client) Close(ctx context.Context) error {
	var errs []error
	if err := c.am.RemoveContentProviderExternal(ctx, authority, c.token); err != nil {
		errs = append(errs, fmt.Errorf("removeContentProviderExternal(%q): %w", authority, err))
	}
	if err := c.token.Release(ctx); err != nil {
		errs = append(errs, fmt.Errorf("releasing token: %w", err))
	}
	return errors.Join(errs...)
}

// Get returns the value of the named setting; ok is false when it is unset.
func (c *Client) Get(
	ctx context.Context,
	table Table,
	name string,
) (value string, ok bool, err error) {
	attr := content.AttributionSourceState{
		Pid:         int32(os.Getpid()),
		Uid:         int32(os.Getuid()),
		PackageName: callingPackage(),
		Next:        []content.AttributionSourceState{},
	}
	reply, err := c.provider.Call(ctx, attr, authority, "GET_"+string(table), &name, nil)
	if err != nil {
		return "", false, fmt.Errorf("getting %s/%s: %w", table, name, err)
	}
	v, _ := reply.Get("value")
	value, ok = v.(string)
	return value, ok, nil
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
