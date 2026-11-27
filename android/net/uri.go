package net

import "github.com/AndroidGoLab/binder/android/net/types"

// Uri is android.net.Uri; its codec lives in android/net/types so that
// packages split out to break import cycles share the same type.
type Uri = types.Uri
