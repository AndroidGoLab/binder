package validate

// ParcelableType represents a reference to an AIDL parcelable.
type ParcelableType struct {
	QualifiedName string
}

func (t *ParcelableType) resolvedTypeNode() {}

func (t *ParcelableType) String() string {
	return t.QualifiedName
}

// ParcelableHolderType represents the AIDL ParcelableHolder builtin.
//
// Example: ParcelableHolder is distinct from a declared parcelable.
type ParcelableHolderType struct{}

// resolvedTypeNode marks a parcelable holder as a resolved type.
//
// Example: a ParcelableHolderType can be stored in BuiltinTypes.
func (t *ParcelableHolderType) resolvedTypeNode() {}

// String returns the AIDL name of a parcelable holder.
//
// Example: a holder returns "ParcelableHolder".
func (t *ParcelableHolderType) String() string {
	return "ParcelableHolder"
}
