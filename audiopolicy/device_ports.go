package audiopolicy

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/android/media"
	"github.com/AndroidGoLab/binder/android/media/audio/common"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// ServiceName is the audio policy service's servicemanager name.
const ServiceName servicemanager.ServiceName = "media.audio_policy"

// maxPorts is the count sent to listAudioPorts on releases that still take
// one (android16-qpr1 and later return every port regardless).
const maxPorts = 1024

// DevicePort is an audio device port with the names the platform renders
// for it in the audio policy dump.
type DevicePort struct {
	DumpDevice
	Port media.AudioPortFw
}

// DevicePorts lists the audio device ports (sources and sinks) of
// media.audio_policy and names each from the service's own dump, joined
// by port ID. It fails if a listed port has no device line in the dump.
//
// Reading the dump needs android.permission.DUMP (shell and root have it).
func DevicePorts(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
) ([]DevicePort, error) {
	svc, err := sm.GetService(ctx, ServiceName)
	if err != nil {
		return nil, fmt.Errorf("audiopolicy: %w", err)
	}

	// The out array is requested with length 0: the C++ server allocates the
	// requested length and appends ports to it, so a non-zero length prefixes
	// the result with empty ports, and a large one fails the transaction
	// outright (1024 on a Pixel 6a). count bounds the reply.
	_, _, ports, err := media.NewAudioPolicyServiceProxy(svc).ListAudioPorts(
		ctx, media.AudioPortRoleNONE, media.AudioPortTypeDEVICE, common.Int{Value: maxPorts}, 0,
	)
	if err != nil {
		return nil, fmt.Errorf("audiopolicy: listAudioPorts: %w", err)
	}

	dump, err := binder.Dump(ctx, svc, nil)
	if err != nil {
		return nil, fmt.Errorf("audiopolicy: %w", err)
	}
	devices, err := ParseDumpDevices(dump)
	if err != nil {
		return nil, err
	}

	result := make([]DevicePort, 0, len(ports))
	for _, port := range ports {
		device, ok := devices[port.Hal.Id]
		if !ok {
			return nil, fmt.Errorf("audiopolicy: port %d (%q) has no device line in the dump", port.Hal.Id, port.Hal.Name)
		}
		result = append(result, DevicePort{DumpDevice: device, Port: port})
	}
	return result, nil
}
