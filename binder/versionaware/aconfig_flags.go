package versionaware

import (
	"context"

	"github.com/AndroidGoLab/binder/aconfig"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/facebookincubator/go-belt/tool/logger"
)

// aconfigFlags returns the device's read-only flag snapshot, loaded once.
// A flag file that cannot be read leaves every flag unknown (nil).
func (t *Transport) aconfigFlags() parcel.AconfigFlags {
	t.aconfigOnce.Do(func() {
		flags, err := aconfig.Load(aconfig.SystemFlagsPath)
		if err != nil {
			logger.Warnf(context.Background(), "versionaware: aconfig flags unknown: %v", err)
			return
		}
		t.aconfigSnapshot = flags
	})
	return t.aconfigSnapshot
}
