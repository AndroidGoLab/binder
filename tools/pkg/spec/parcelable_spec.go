package spec

// ParcelableSpec describes an AIDL parcelable (struct).
//
// Example: a source-confined Java layout records exact wire fields without changing the AIDL name.
type ParcelableSpec struct {
	Name string `yaml:"name"`

	Fields      []FieldSpec    `yaml:"fields,omitempty"`
	Constants   []ConstantSpec `yaml:"constants,omitempty"`
	NestedTypes []string       `yaml:"nested_types,omitempty"`
	Annotations []string       `yaml:"annotations,omitempty"`

	// JavaWireFormat describes the field serialization order and methods
	// as extracted from the Java writeToParcel() implementation.
	// Present only when java2spec has analyzed the corresponding Java class.
	JavaWireFormat []JavaWireField `yaml:"java_wire_format,omitempty"`

	// JavaBodyOnly describes an exact dependency body without a public creator.
	JavaBodyOnly bool `yaml:"java_body_only,omitempty"`

	// JavaNominalOnly retains a verified identity without projecting a Go body.
	JavaNominalOnly bool `yaml:"java_nominal_only,omitempty"`

	// ConfinedJavaCodec marks a source-verified layout that must pass coverage
	// checks before it can implement parcel.Parcelable.
	ConfinedJavaCodec bool     `yaml:"confined_java_codec,omitempty"`
	JavaWireNotes     []string `yaml:"java_wire_notes,omitempty"`

	// NativeParcelable marks a parcelable whose wire format is defined
	// by native C++/JNI code rather than AIDL fields. The codegen skips
	// these types; hand-written implementations are provided via native_impls/.
	NativeParcelable bool `yaml:"native_parcelable,omitempty"`
}
