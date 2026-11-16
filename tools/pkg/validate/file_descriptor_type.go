package validate

// FileDescriptorType represents ParcelFileDescriptor.
type FileDescriptorType struct{}

func (t *FileDescriptorType) resolvedTypeNode() {}

func (t *FileDescriptorType) String() string {
	return "ParcelFileDescriptor"
}

// RawFileDescriptorType represents an AIDL raw file descriptor.
//
// Example: FileDescriptor is distinct from ParcelFileDescriptor.
type RawFileDescriptorType struct{}

// resolvedTypeNode marks a raw file descriptor as a resolved type.
//
// Example: a RawFileDescriptorType can be stored in BuiltinTypes.
func (t *RawFileDescriptorType) resolvedTypeNode() {}

// String returns the AIDL name of a raw file descriptor.
//
// Example: a raw descriptor returns "FileDescriptor".
func (t *RawFileDescriptorType) String() string {
	return "FileDescriptor"
}
