package parcel

import (
	"errors"
	"fmt"
)

// ErrIncompleteCodec identifies a present value that cannot be encoded or decoded faithfully.
//
// Example: errors.Is(err, parcel.ErrIncompleteCodec) identifies a non-null nominal value.
var ErrIncompleteCodec = errors.New("incomplete parcelable codec")

// ErrIncompleteResult identifies a present method return that cannot be decoded faithfully.
//
// Example: errors.Is(err, parcel.ErrIncompleteResult) identifies an undecoded return value.
var ErrIncompleteResult = fmt.Errorf("result: %w", ErrIncompleteCodec)
