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
	"strings"

	"github.com/AndroidGoLab/binder/android/app"
	"github.com/AndroidGoLab/binder/android/content"
	androidos "github.com/AndroidGoLab/binder/android/os"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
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
	// identity is the caller the provider attributes calls to; the binder
	// connection that reached the activity manager owns it.
	identity binder.CallerIdentity
}

// tokenDescriptor names the client token passed to getContentProviderExternal.
const tokenDescriptor = "binder.settings.token"

// NewClient acquires the settings content provider from the activity
// manager binder (servicemanager.ActivityService). Taking the binder rather
// than a service manager lets any service lookup supply it. Call Close to
// release the provider.
func NewClient(
	ctx context.Context,
	amBinder binder.IBinder,
) (*Client, error) {
	token := binder.NewTokenBinder(tokenDescriptor)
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
		identity: amBinder.Identity(),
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

// Setting is one row of a Settings table.
type Setting struct {
	Name string
	// Value is the provider's text; a null value reads "null", as in
	// `settings list`.
	Value string
}

// List returns every setting in table, in the provider's order, from
// SettingsProvider's LIST_<table> call (the one `settings list` makes). Its
// reply is an ArrayList of "name=value" lines under "result_settings_list"
// (SettingsProvider.buildSettingsList).
func (c *Client) List(
	ctx context.Context,
	table Table,
) ([]Setting, error) {
	reply, err := c.provider.Call(ctx, c.attributionSource(), authority, "LIST_"+string(table), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", table, err)
	}
	v, _ := reply.Get("result_settings_list")
	lines, ok := v.(parcel.ListValue)
	if !ok {
		return nil, fmt.Errorf("listing %s: reply has no settings list (got %T)", table, v)
	}
	settings := make([]Setting, 0, len(lines))
	for _, line := range lines {
		s, ok := line.(parcel.StringValue)
		if !ok {
			return nil, fmt.Errorf("listing %s: non-string line %#v", table, line)
		}
		name, value, ok := strings.Cut(string(s), "=")
		if !ok {
			return nil, fmt.Errorf("listing %s: line %q has no '='", table, s)
		}
		settings = append(settings, Setting{Name: name, Value: value})
	}
	return settings, nil
}

// Get returns the value of the named setting; ok is false when it is unset.
func (c *Client) Get(
	ctx context.Context,
	table Table,
	name string,
) (value string, ok bool, err error) {
	reply, err := c.provider.Call(ctx, c.attributionSource(), authority, "GET_"+string(table), &name, nil)
	if err != nil {
		return "", false, fmt.Errorf("getting %s/%s: %w", table, name, err)
	}
	v, _ := reply.Get("value")
	s, ok := v.(parcel.StringValue)
	return string(s), ok, nil
}

// attributionSource identifies the client's caller to the provider.
//
// Example: a root process is attributed to uid 0 and package "root".
func (c *Client) attributionSource() content.AttributionSourceState {
	return content.AttributionSourceState{
		Pid:         c.identity.PID,
		Uid:         c.identity.UID,
		PackageName: c.identity.PackageName,
	}
}
