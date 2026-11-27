// List audio device ports with the names the audio policy service renders
// for them (tag name, legacy type, address), via listAudioPorts joined with
// the media.audio_policy binder dump. Needs the DUMP permission (shell).
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/audio_device_ports ./examples/audio_device_ports/
//	adb push build/audio_device_ports /data/local/tmp/ && adb shell /data/local/tmp/audio_device_ports
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/audiopolicy"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/servicemanager"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	driver, err := kernelbinder.Open(ctx, binder.WithMapSize(128*1024))
	if err != nil {
		return fmt.Errorf("open binder: %w", err)
	}
	defer driver.Close(ctx)

	transport, err := versionaware.NewTransport(ctx, driver, 0)
	if err != nil {
		return fmt.Errorf("version-aware transport: %w", err)
	}

	ports, err := audiopolicy.DevicePorts(ctx, servicemanager.New(transport))
	if err != nil {
		return err
	}
	for _, port := range ports {
		fmt.Printf("Port ID: %d; %s role=%d\n", port.ID, port.DumpDevice, port.Port.Sys.Role)
	}
	return nil
}
