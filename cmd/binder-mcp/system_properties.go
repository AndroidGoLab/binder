//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/sysprop"
)

// getprops reads the named system properties in process, each as
// `getprop NAME` prints it: an unset property or one whose SELinux context
// the caller may not read is empty.
//
// Example: values, err := getprops("persist.sys.locale", "ro.product.locale").
func getprops(names ...string) (_ []string, _err error) {
	props, err := sysprop.Open()
	if err != nil {
		return nil, fmt.Errorf("opening system properties: %w", err)
	}
	defer func() { _err = errors.Join(_err, props.Close()) }()

	values := make([]string, len(names))
	for i, name := range names {
		v, err := props.Get(name)
		switch {
		case err == nil:
			values[i] = v
		case errors.Is(err, sysprop.ErrNotFound), errors.Is(err, os.ErrPermission):
		default:
			return nil, fmt.Errorf("reading property %q: %w", name, err)
		}
	}
	return values, nil
}

// allProperties returns every system property the caller may read, as
// `getprop` lists them.
//
// Example: props, err := allProperties().
func allProperties() (_ []sysprop.Property, _err error) {
	props, err := sysprop.Open()
	if err != nil {
		return nil, fmt.Errorf("opening system properties: %w", err)
	}
	defer func() { _err = errors.Join(_err, props.Close()) }()
	return props.All()
}
