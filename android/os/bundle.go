package os

import "github.com/AndroidGoLab/binder/android/os/types"

// Bundle is android.os.Bundle; it lives in android/os/types so that
// packages split out to break import cycles share the same type.
//
// Example: the extras of an Intent.
type Bundle = types.Bundle
