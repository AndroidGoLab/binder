package versionaware

import (
	"os"
	"strings"
	"sync"

	"github.com/AndroidGoLab/binder/aconfig"
	"github.com/AndroidGoLab/binder/dexfield"
	"github.com/AndroidGoLab/binder/parcel"
)

// deviceImageFlags is this device's aconfig snapshot, loaded once per process
// on first use. The local transport runs on the target, so its own image is
// the target's image.
//
// Example: flags, err := deviceImageFlags().
var deviceImageFlags = sync.OnceValues(
	// loadDeviceImageFlags reads every container's flag file under "/".
	//
	// Example: called once by the first DeviceWireFeatures.Feature query.
	func() (*aconfig.Flags, error) { return aconfig.LoadImage(os.DirFS("/")) },
)

// DeviceWireFeatures answers wire features from the device this process
// runs on: "aconfig:" names from its flag files at its API level, and
// "dexfield:" names from its framework classes.
//
// Example: binder-proxyd evaluates a remote host's feature queries with it.
type DeviceWireFeatures struct {
	APILevel int
}

var _ parcel.WireFeatures = DeviceWireFeatures{}

// Feature reports a wire feature of this device; an unreadable flag image,
// an unreadable framework, or an unrecognized name is unknown.
//
// Example: enabled, known := DeviceWireFeatures{APILevel: 36}.Feature("aconfig:android.security.prevent_intent_redirect").
func (d DeviceWireFeatures) Feature(name string) (enabled, known bool) {
	switch {
	case strings.HasPrefix(name, parcel.FeatureAconfigPrefix):
		flags, err := deviceImageFlags()
		if err != nil {
			return false, false
		}
		return flags.AconfigFlag(strings.TrimPrefix(name, parcel.FeatureAconfigPrefix), d.APILevel)
	case strings.HasPrefix(name, parcel.FeatureDexFieldPrefix):
		member := strings.TrimPrefix(name, parcel.FeatureDexFieldPrefix)
		i := strings.LastIndexByte(member, '.')
		if i <= 0 || i == len(member)-1 {
			return false, false
		}
		return dexfield.Has(member[:i], member[i+1:])
	default:
		return false, false
	}
}
