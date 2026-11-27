// Probe how real services treat a nil (null, -1 length) array argument
// versus an empty one, through the generated proxies: the camera service
// (native, rejects a null length), the audio policy service and the app ops
// service (Java, where null means "all"). It exits non-zero when a call
// that must succeed fails, or when GetPackagesForOps(nil) disagrees with a
// hand-built null request.
//
// Build:
//
//	GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -o build/nil_array_probe ./examples/nil_array_probe/
//	adb push build/nil_array_probe /data/local/tmp/ && adb shell /data/local/tmp/nil_array_probe
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/android/hardware"
	utils "github.com/AndroidGoLab/binder/android/hardware/camera2/utils"
	"github.com/AndroidGoLab/binder/android/media"
	"github.com/AndroidGoLab/binder/android/media/audio/common"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	iapp "github.com/AndroidGoLab/binder/com/android/internal_/app"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// cameraTargetSDK is the target SDK passed to
// isConcurrentSessionConfigurationSupported.
const cameraTargetSDK = 36

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run probes each service and joins the failures.
//
// Example: run(ctx) on a device, as shell.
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
	sm := servicemanager.New(transport)
	return errors.Join(
		probeCamera(ctx, sm),
		probeAudioPolicy(ctx, sm),
		probeAppOps(ctx, sm),
	)
}

// probeCamera reports the camera service's answers for a nil and an empty
// array, and for the same request with its array length patched to 0 and
// -1. The answers are informational: a native server may reject -1.
//
// Example: probeCamera(ctx, sm).
func probeCamera(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
) error {
	b, err := sm.GetService(ctx, servicemanager.MediaCameraService)
	if err != nil {
		return fmt.Errorf("camera: %w", err)
	}
	rec := &recordingBinder{IBinder: b}
	ok, err := hardware.NewCameraServiceProxy(rec).IsConcurrentSessionConfigurationSupported(ctx, nil, cameraTargetSDK)
	fmt.Printf("camera IsConcurrentSessionConfigurationSupported(nil): ok=%v err=%v\n", ok, err)
	ok, err = hardware.NewCameraServiceProxy(b).IsConcurrentSessionConfigurationSupported(ctx, []utils.CameraIdAndSessionConfiguration{}, cameraTargetSDK)
	fmt.Printf("camera IsConcurrentSessionConfigurationSupported([]{}): ok=%v err=%v\n", ok, err)
	if rec.request == nil {
		return nil
	}

	token := parcel.New()
	token.WriteInterfaceToken(hardware.DescriptorICameraService)
	lengthOffset := len(token.Data())
	for _, length := range []int32{0, -1} {
		request := append([]byte(nil), rec.request...)
		binary.LittleEndian.PutUint32(request[lengthOffset:], uint32(length))
		reply, err := b.Transact(ctx, rec.code, 0, parcel.FromBytes(request))
		if err == nil {
			err = binder.ReadStatus(reply)
		}
		fmt.Printf("camera raw request, array length %d: err=%v\n", length, err)
	}
	return nil
}

// probeAudioPolicy calls canBeSpatialized with a nil device list, which a
// Java server must accept.
//
// Example: probeAudioPolicy(ctx, sm).
func probeAudioPolicy(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
) error {
	b, err := sm.GetService(ctx, servicemanager.ServiceName("media.audio_policy"))
	if err != nil {
		return fmt.Errorf("audio policy: %w", err)
	}
	attr := &common.AudioAttributes{Usage: common.AudioUsageMEDIA}
	ok, err := media.NewAudioPolicyServiceProxy(b).CanBeSpatialized(ctx, attr, &common.AudioConfig{}, nil)
	fmt.Printf("audiopolicy CanBeSpatialized(attr, cfg, nil): ok=%v err=%v\n", ok, err)
	if err != nil {
		return fmt.Errorf("audio policy CanBeSpatialized(nil): %w", err)
	}
	return nil
}

// probeAppOps checks that GetPackagesForOps(nil) asks for every package:
// its result must be non-empty and as long as a hand-built null request's.
//
// Example: probeAppOps(ctx, sm).
func probeAppOps(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
) error {
	b, err := sm.GetService(ctx, servicemanager.AppOpsService)
	if err != nil {
		return fmt.Errorf("app ops: %w", err)
	}
	pkgs, err := iapp.NewAppOpsServiceProxy(b).GetPackagesForOps(ctx, nil)
	fmt.Printf("appops GetPackagesForOps(nil): n=%d err=%v\n", len(pkgs), err)
	if err != nil {
		return fmt.Errorf("app ops GetPackagesForOps(nil): %w", err)
	}
	raw, err := rawPackagesForOpsCount(ctx, b)
	fmt.Printf("appops hand-built null request: n=%d err=%v\n", raw, err)
	switch {
	case err != nil:
		return fmt.Errorf("app ops hand-built null request: %w", err)
	case len(pkgs) == 0:
		return errors.New("app ops GetPackagesForOps(nil) returned no packages")
	case int32(len(pkgs)) != raw:
		return fmt.Errorf("app ops GetPackagesForOps(nil) returned %d packages, the null request %d", len(pkgs), raw)
	}
	return nil
}

// rawPackagesForOpsCount sends a hand-built getPackagesForOps(null) and
// returns the reply list length.
//
// Example: the reference count for probeAppOps.
func rawPackagesForOpsCount(
	ctx context.Context,
	b binder.IBinder,
) (int32, error) {
	code, err := b.ResolveCode(ctx, iapp.DescriptorIAppOpsService, iapp.MethodIAppOpsServiceGetPackagesForOps)
	if err != nil {
		return 0, err
	}
	data := parcel.New()
	data.WriteInterfaceToken(iapp.DescriptorIAppOpsService)
	data.WriteInt32(-1)
	reply, err := b.Transact(ctx, code, 0, data)
	if err != nil {
		return 0, err
	}
	if err := binder.ReadStatus(reply); err != nil {
		return 0, err
	}
	return reply.ReadInt32()
}

// recordingBinder keeps the last request sent through it.
//
// Example: capture a generated proxy's request bytes to replay them patched.
type recordingBinder struct {
	binder.IBinder
	code    binder.TransactionCode
	request []byte
}

// Transact records the request and forwards it.
//
// Example: rec.Transact via a proxy built on rec.
func (r *recordingBinder) Transact(
	ctx context.Context,
	code binder.TransactionCode,
	flags binder.TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	r.code = code
	r.request = append([]byte(nil), data.Data()...)
	return r.IBinder.Transact(ctx, code, flags, data)
}
