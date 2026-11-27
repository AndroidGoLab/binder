// Read a Settings value over binder.
//
// Usage: settings_get system|secure|global <name>
//
// Prints the value, or "<unset>" (exit status 3) when the setting is missing.
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/settings_get ./examples/settings_get/
//	adb push build/settings_get /data/local/tmp/ && adb shell /data/local/tmp/settings_get system screen_off_timeout
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/servicemanager"
	"github.com/AndroidGoLab/binder/settings"
)

const exitUnset = 3

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "usage: %s system|secure|global <name>\n", os.Args[0])
		os.Exit(2)
	}
	ok, err := run(context.Background(), settings.Table(os.Args[1]), os.Args[2])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if !ok {
		os.Exit(exitUnset)
	}
}

func run(ctx context.Context, table settings.Table, name string) (_ok bool, _err error) {
	drv, err := kernelbinder.Open(ctx, binder.WithMapSize(128*1024))
	if err != nil {
		return false, fmt.Errorf("open binder: %w", err)
	}
	defer drv.Close(ctx)
	transport, err := versionaware.NewTransport(ctx, drv, 0)
	if err != nil {
		return false, fmt.Errorf("version-aware transport: %w", err)
	}

	am, err := servicemanager.New(transport).GetService(ctx, servicemanager.ActivityService)
	if err != nil {
		return false, fmt.Errorf("get activity service: %w", err)
	}
	client, err := settings.NewClient(ctx, am)
	if err != nil {
		return false, err
	}
	defer func() {
		if err := client.Close(ctx); err != nil && _err == nil {
			_err = err
		}
	}()

	value, ok, err := client.Get(ctx, table, name)
	if err != nil {
		return false, err
	}
	if !ok {
		fmt.Println("<unset>")
		return false, nil
	}
	fmt.Println(value)
	return true, nil
}
