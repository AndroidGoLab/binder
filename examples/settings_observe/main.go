// Read a Settings value and print change notifications for it, over binder.
//
// Usage: settings_observe [system|secure|global] <name> [seconds]
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/settings_observe ./examples/settings_observe/
//	adb push build/settings_observe /data/local/tmp/ && adb shell /data/local/tmp/settings_observe system screen_brightness 30
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/servicemanager"
	"github.com/AndroidGoLab/binder/settings"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "usage: %s system|secure|global <name> [seconds]\n", os.Args[0])
		os.Exit(2)
	}
	table, name := settings.Table(os.Args[1]), os.Args[2]
	wait := 30 * time.Second
	if len(os.Args) > 3 {
		s, err := strconv.Atoi(os.Args[3])
		if err != nil {
			fmt.Fprintf(os.Stderr, "bad seconds: %v\n", err)
			os.Exit(2)
		}
		wait = time.Duration(s) * time.Second
	}
	if err := run(context.Background(), table, name, wait); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, table settings.Table, name string, wait time.Duration) error {
	drv, err := kernelbinder.Open(ctx, binder.WithMapSize(128*1024))
	if err != nil {
		return fmt.Errorf("open binder: %w", err)
	}
	defer drv.Close(ctx)
	transport, err := versionaware.NewTransport(ctx, drv, 0)
	if err != nil {
		return fmt.Errorf("version-aware transport: %w", err)
	}
	sm := servicemanager.New(transport)

	client, err := settings.NewClient(ctx, sm)
	if err != nil {
		return err
	}
	defer client.Close(ctx)

	get := func() {
		v, ok, err := client.Get(ctx, table, name)
		switch {
		case err != nil:
			fmt.Printf("get %s/%s: error: %v\n", table, name, err)
		case !ok:
			fmt.Printf("get %s/%s: <unset>\n", table, name)
		default:
			fmt.Printf("get %s/%s = %q\n", table, name, v)
		}
	}
	get()

	changes := make(chan settings.Change, 16)
	obs, err := settings.Observe(ctx, sm, settings.URI(table, name), false, func(c settings.Change) {
		select {
		case changes <- c:
		default:
		}
	})
	if err != nil {
		return err
	}
	defer obs.Close(ctx)
	fmt.Printf("observing %s for %v\n", settings.URI(table, name), wait)

	deadline := time.After(wait)
	for {
		select {
		case c := <-changes:
			fmt.Printf("onChange self=%v uris=%v flags=%#x user=%d\n", c.SelfChange, c.URIs, c.Flags, c.UserID)
			get()
		case <-deadline:
			return nil
		}
	}
}
