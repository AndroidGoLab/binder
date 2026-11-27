//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/facebookincubator/go-belt/tool/logger"

	"github.com/AndroidGoLab/binder/servicemanager"
	"github.com/AndroidGoLab/binder/settings"
)

// getSetting reads one setting over binder; ok is false when it is unset.
func (ts *ToolSet) getSetting(
	ctx context.Context,
	table settings.Table,
	name string,
) (value string, ok bool, err error) {
	err = ts.withSettings(ctx, func(c *settings.Client) error {
		value, ok, err = c.Get(ctx, table, name)
		return err
	})
	return value, ok, err
}

// withSettings runs fn with a settings provider client acquired through the
// activity manager and releases the provider afterwards.
func (ts *ToolSet) withSettings(
	ctx context.Context,
	fn func(*settings.Client) error,
) (_err error) {
	am, err := ts.sm.CheckService(ctx, servicemanager.ActivityService)
	if err != nil {
		return fmt.Errorf("activity service: %w", err)
	}
	if am == nil {
		return errors.New("activity service unavailable")
	}
	client, err := settings.NewClient(ctx, am)
	if err != nil {
		return fmt.Errorf("settings provider: %w", err)
	}
	defer func() {
		if err := client.Close(ctx); err != nil {
			if _err == nil {
				_err = err
				return
			}
			logger.Warnf(ctx, "closing settings client: %v", err)
		}
	}()
	return fn(client)
}
