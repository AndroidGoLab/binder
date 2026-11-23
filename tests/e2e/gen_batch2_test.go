//go:build e2e || e2e_root

package e2e

import (
	"context"
	"errors"
	"testing"

	aidlerrors "github.com/AndroidGoLab/binder/errors"
	genIntegrity "github.com/AndroidGoLab/binder/android/content/integrity"
	genNN "github.com/AndroidGoLab/binder/android/hardware/neuralnetworks"
	genKeystore2 "github.com/AndroidGoLab/binder/android/system/keystore2"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// isPermissionError returns true if the error is an AIDL security or
// service-specific exception (which proves the proxy round-trip worked).
func isPermissionError(err error) bool {
	var se *aidlerrors.StatusError
	if !errors.As(err, &se) {
		return false
	}
	return se.Exception == aidlerrors.ExceptionSecurity ||
		se.Exception == aidlerrors.ExceptionServiceSpecific
}

// --- Batch 2: HAL hardware services ---

// --- Batch 3: system services + keystore/suspend ---

func TestGenBatch2_Keystore2_GetNumberOfEntries(t *testing.T) {
	ctx := context.Background()
	driver := openBinder(t)
	svc := getService(ctx, t, driver, "android.system.keystore2.IKeystoreService/default")

	proxy := genKeystore2.NewKeystoreServiceProxy(svc)
	count, err := proxy.GetNumberOfEntries(ctx, genKeystore2.DomainSELINUX, 0)
	if err != nil {
		// Keystore2 requires privileged access — see TestUsecase_KeystoreOps_Root
		// in usecase_root_test.go for the root-context version.
		requireOrSkip(t, err)
		return
	}
	t.Logf("GetNumberOfEntries(SELINUX, 0): %d", count)
}

// AppHibernation tests removed: IAppHibernationService proxy not generated.

func TestGenBatch2_AppIntegrity_GetCurrentRuleSetVersion(t *testing.T) {
	ctx := context.Background()
	driver := openBinder(t)
	svc := getService(ctx, t, driver, "app_integrity")

	proxy := genIntegrity.NewAppIntegrityManagerProxy(svc)
	version, err := proxy.GetCurrentRuleSetVersion(ctx)
	if err != nil {
		if isPermissionError(err) {
			t.Logf("GetCurrentRuleSetVersion: permission denied (expected): %v", err)
			return
		}
		requireOrSkip(t, err)
	}
	t.Logf("GetCurrentRuleSetVersion: %s", version)
}

func TestGenBatch2_AppIntegrity_GetCurrentRuleSetProvider(t *testing.T) {
	ctx := context.Background()
	driver := openBinder(t)
	svc := getService(ctx, t, driver, "app_integrity")

	proxy := genIntegrity.NewAppIntegrityManagerProxy(svc)
	provider, err := proxy.GetCurrentRuleSetProvider(ctx)
	if err != nil {
		if isPermissionError(err) {
			t.Logf("GetCurrentRuleSetProvider: permission denied (expected): %v", err)
			return
		}
		requireOrSkip(t, err)
	}
	t.Logf("GetCurrentRuleSetProvider: %s", provider)
}

// --- Multi-service summary for batch 2+3 ---

func TestGenBatch2_MultiService(t *testing.T) {
	ctx := context.Background()
	driver := openBinder(t)
	sm := servicemanager.New(driver)

	type serviceTest struct {
		description string
		testFunc    func(t *testing.T)
	}

	tests := []serviceTest{
		{
			description: "NeuralNetworks.GetVersionString",
			testFunc: func(t *testing.T) {
				svc, err := sm.GetService(ctx, servicemanager.ServiceName("android.hardware.neuralnetworks.IDevice/nnapi-sample_all"))
				requireOrSkip(t, err)
				proxy := genNN.NewDeviceProxy(svc)
				ver, err := proxy.GetVersionString(ctx)
				requireOrSkip(t, err)
				t.Logf("  version: %s", ver)
			},
		},
		{
			description: "NeuralNetworks.GetType",
			testFunc: func(t *testing.T) {
				svc, err := sm.GetService(ctx, servicemanager.ServiceName("android.hardware.neuralnetworks.IDevice/nnapi-sample_all"))
				requireOrSkip(t, err)
				proxy := genNN.NewDeviceProxy(svc)
				devType, err := proxy.GetType(ctx)
				requireOrSkip(t, err)
				t.Logf("  type: %d", devType)
			},
		},
		{
			description: "Keystore2.GetNumberOfEntries",
			testFunc: func(t *testing.T) {
				svc, err := sm.GetService(ctx, servicemanager.ServiceName("android.system.keystore2.IKeystoreService/default"))
				requireOrSkip(t, err)
				proxy := genKeystore2.NewKeystoreServiceProxy(svc)
				_, err = proxy.GetNumberOfEntries(ctx, genKeystore2.DomainSELINUX, 0)
				if err != nil && isPermissionError(err) {
					t.Logf("  permission denied (expected)")
					return
				}
				requireOrSkip(t, err)
			},
		},
		{
			description: "AppIntegrity.GetCurrentRuleSetVersion",
			testFunc: func(t *testing.T) {
				svc, err := sm.GetService(ctx, servicemanager.AppIntegrityService)
				requireOrSkip(t, err)
				proxy := genIntegrity.NewAppIntegrityManagerProxy(svc)
				_, err = proxy.GetCurrentRuleSetVersion(ctx)
				if err != nil && isPermissionError(err) {
					t.Logf("  permission denied (expected)")
					return
				}
				requireOrSkip(t, err)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			tt.testFunc(t)
		})
	}
}
