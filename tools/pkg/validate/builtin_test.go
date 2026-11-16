package validate

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsBuiltin(t *testing.T) {
	builtins := []string{
		"void", "boolean", "byte", "char", "int", "long",
		"float", "double", "String", "IBinder", "ParcelFileDescriptor",
	}
	for _, name := range builtins {
		assert.True(t, IsBuiltin(name), "expected %q to be builtin", name)
	}

	assert.False(t, IsBuiltin("MyCustomType"))
	assert.False(t, IsBuiltin("List"))
	assert.False(t, IsBuiltin("Map"))
	assert.False(t, IsBuiltin(""))
}

func TestBuiltinTypesString(t *testing.T) {
	assert.Equal(t, "void", BuiltinTypes["void"].String())
	assert.Equal(t, "int", BuiltinTypes["int"].String())
	assert.Equal(t, "String", BuiltinTypes["String"].String())
	assert.Equal(t, "IBinder", BuiltinTypes["IBinder"].String())
	assert.Equal(t, "ParcelFileDescriptor", BuiltinTypes["ParcelFileDescriptor"].String())
}

// TestRawFileDescriptorBuiltin distinguishes raw descriptors from parcelables.
//
// Example: FileDescriptor and ParcelFileDescriptor retain distinct identities.
func TestRawFileDescriptorBuiltin(t *testing.T) {
	t.Parallel()
	raw, ok := BuiltinTypes["FileDescriptor"]
	if !assert.True(t, ok) {
		return
	}
	assert.Equal(t, "FileDescriptor", raw.String())
	assert.IsType(t, &RawFileDescriptorType{}, raw)
	assert.NotEqual(t, raw.String(), BuiltinTypes["ParcelFileDescriptor"].String())
	assert.False(t, IsBuiltin("vendor.FileDescriptor"))
}

// TestBuiltinTypesCoverSharedIdentities checks the exposed non-container table.
//
// Example: CharSequence retains its identity rather than becoming String.
func TestBuiltinTypesCoverSharedIdentities(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"void", "boolean", "byte", "char", "int", "long", "float", "double", "String", "CharSequence", "IBinder", "FileDescriptor", "ParcelFileDescriptor", "ParcelableHolder"} {
		resolved, ok := BuiltinTypes[name]
		if assert.True(t, ok, "%s", name) {
			assert.Equal(t, name, resolved.String())
		}
	}
	assert.NotEqual(t, BuiltinTypes["String"], BuiltinTypes["CharSequence"])
}

// TestParcelableHolderBuiltin distinguishes the holder from user parcelables.
//
// Example: vendor.ParcelableHolder is not the builtin.
func TestParcelableHolderBuiltin(t *testing.T) {
	t.Parallel()
	holder, ok := BuiltinTypes["ParcelableHolder"]
	if !assert.True(t, ok) {
		return
	}
	assert.IsType(t, &ParcelableHolderType{}, holder)
	assert.Equal(t, "ParcelableHolder", holder.String())
	assert.True(t, IsBuiltin("ParcelableHolder"))
	assert.False(t, IsBuiltin("vendor.ParcelableHolder"))
}
