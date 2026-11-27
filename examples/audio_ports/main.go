// List audio device ports via IAudioPolicyService.listAudioPorts.
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/audio_ports ./examples/audio_ports/
//	adb push build/audio_ports /data/local/tmp/ && adb shell /data/local/tmp/audio_ports
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/android/media"
	"github.com/AndroidGoLab/binder/android/media/audio/common"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/servicemanager"
)

func main() {
	role := flag.Int("role", int(media.AudioPortRoleSOURCE), "AudioPortRole (0 NONE, 1 SOURCE, 2 SINK)")
	portType := flag.Int("type", int(media.AudioPortTypeDEVICE), "AudioPortType (0 NONE, 1 DEVICE, 2 MIX)")
	request := flag.Int("request", 0, "ports to request; 0 requests the total")
	flag.Parse()

	if err := run(context.Background(), media.AudioPortRole(*role), media.AudioPortType(*portType), int32(*request)); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func run(
	ctx context.Context,
	role media.AudioPortRole,
	portType media.AudioPortType,
	request int32,
) error {
	driver, err := kernelbinder.Open(ctx, binder.WithMapSize(128*1024))
	if err != nil {
		return fmt.Errorf("open binder: %w", err)
	}
	defer driver.Close(ctx)

	transport, err := versionaware.NewTransport(ctx, driver, 0)
	if err != nil {
		return fmt.Errorf("version-aware transport: %w", err)
	}

	svc, err := servicemanager.New(transport).GetService(ctx, "media.audio_policy")
	if err != nil {
		return fmt.Errorf("get media.audio_policy: %w", err)
	}
	policy := media.NewAudioPolicyServiceProxy(svc)

	// Query the total with count=0, then request ports, as
	// AudioSystem::listAudioPorts does. The request size is the inout count;
	// the server appends ports to the out vector, so ports stays empty.
	var count common.Int
	var ports []media.AudioPortFw
	if _, err := policy.ListAudioPorts(ctx, role, portType, &count, &ports); err != nil {
		return fmt.Errorf("listAudioPorts (count): %w", err)
	}
	total := count.Value
	if request > 0 {
		count.Value = request
	}
	requested := count.Value
	ports = nil
	generation, err := policy.ListAudioPorts(ctx, role, portType, &count, &ports)
	if err != nil {
		return fmt.Errorf("listAudioPorts: %w", err)
	}

	fmt.Printf("generation=%d total=%d requested=%d count=%d returned=%d\n", generation, total, requested, count.Value, len(ports))
	for _, port := range ports {
		fmt.Printf("id=%d name=%q role=%d type=%d\n", port.Hal.Id, port.Hal.Name, port.Sys.Role, port.Sys.Type)
	}
	return nil
}
