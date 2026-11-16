package validate

// StringType represents the AIDL String type (UTF-16 or UTF-8).
type StringType struct {
	UTF8 bool // true if @utf8InCpp annotated
}

func (t *StringType) resolvedTypeNode() {}

func (t *StringType) String() string {
	if t.UTF8 {
		return "String(utf8)"
	}
	return "String"
}

// CharSequenceType represents the AIDL CharSequence type.
//
// Example: CharSequence retains its identity separately from String.
type CharSequenceType struct{}

// resolvedTypeNode marks CharSequence as a resolved type.
//
// Example: a CharSequenceType can be stored in BuiltinTypes.
func (t *CharSequenceType) resolvedTypeNode() {}

// String returns the AIDL name of CharSequence.
//
// Example: a CharSequenceType returns "CharSequence".
func (t *CharSequenceType) String() string {
	return "CharSequence"
}
