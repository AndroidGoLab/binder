package spec

// JavaWireBinding carries source-proven identities, or an explicit failure.
//
// Example: a super call names its immediate superclass in Declaration and
// the ancestor supplying writeToParcel in Writer.
type JavaWireBinding struct {
	Declaration string `yaml:"declaration,omitempty"`
	Writer      string `yaml:"writer,omitempty"`
	Error       string `yaml:"error,omitempty"`
	// BodyWriter records a direct one-argument layout, never a typed creator.
	BodyWriter bool `yaml:"body_writer,omitempty" json:",omitempty"`
}

// JavaWireField describes one field's serialization in the Java
// writeToParcel() method. Used to generate Go marshal/unmarshal
// code that matches the Java wire format.
//
// Example: a delegated creator carries its resolved declaring identity in Binding.
type JavaWireField struct {
	Name         string           `yaml:"name"`
	WriteMethod  string           `yaml:"write_method"`
	Condition    string           `yaml:"condition,omitempty"`
	DelegateType string           `yaml:"delegate_type,omitempty"`
	Binding      *JavaWireBinding `yaml:"binding,omitempty" json:",omitempty"`
	Elements     []JavaWireField  `yaml:"elements,omitempty"`
}
