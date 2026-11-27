//go:build e2e || e2e_root

package e2e

import (
	"context"
	"fmt"

	genOs "github.com/AndroidGoLab/binder/android/os"
)

// readBatteryProperty returns the value IBatteryPropertiesRegistrar.getProperty
// writes to its out BatteryProperty; the method result is only a status.
func readBatteryProperty(
	ctx context.Context,
	registrar genOs.IBatteryPropertiesRegistrar,
	id int32,
) (int64, error) {
	var prop genOs.BatteryProperty
	status, err := registrar.GetProperty(ctx, id, &prop)
	if err != nil {
		return 0, err
	}
	if status != 0 {
		return 0, fmt.Errorf("getProperty(%d): status %d", id, status)
	}
	return prop.ValueLong, nil
}
