// Read energy meter rails from the IPowerStats HAL.
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/power_stats ./examples/power_stats/
//	adb push build/power_stats /data/local/tmp/ && adb shell su 0 /data/local/tmp/power_stats
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/android/hardware/power/stats"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/servicemanager"
)

const serviceName = servicemanager.ServiceName(stats.DescriptorIPowerStats + "/default")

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

	svc, err := servicemanager.New(transport).GetService(ctx, serviceName)
	if err != nil {
		return fmt.Errorf("get %s: %w", serviceName, err)
	}
	powerStats := stats.NewPowerStatsProxy(svc)

	channels, err := powerStats.GetEnergyMeterInfo(ctx)
	if err != nil {
		return fmt.Errorf("getEnergyMeterInfo: %w", err)
	}
	names := make(map[int32]string, len(channels))
	for _, ch := range channels {
		names[ch.Id] = ch.Subsystem + "/" + ch.Name
	}

	// A nil channel list reads every rail.
	measurements, err := powerStats.ReadEnergyMeter(ctx, nil)
	if err != nil {
		return fmt.Errorf("readEnergyMeter: %w", err)
	}
	fmt.Printf("channels=%d measurements=%d\n", len(channels), len(measurements))
	for _, m := range measurements {
		fmt.Printf("id=%d rail=%s timestamp_ms=%d duration_ms=%d energy_uws=%d\n",
			m.Id, names[m.Id], m.TimestampMs, m.DurationMs, m.EnergyUWs)
	}
	return nil
}
