package types

import "github.com/AndroidGoLab/binder/parcel"

// Bundle is android.os.Bundle. Its wire format, BaseBundle with
// Parcel.writeValue values, is shared with PersistableBundle and every
// writeValue container, so parcel owns the one codec; generated code
// resolves android.os.Bundle into this package, hence the alias.
//
// Example: the extras of an Intent, or a ContentProvider.call reply.
type Bundle = parcel.BaseBundle
