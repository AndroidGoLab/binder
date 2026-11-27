package parser

// InterfaceDecl represents an AIDL interface declaration.
type InterfaceDecl struct {
	Pos       Position
	Annots    []*Annotation
	IntfName  string
	Oneway    bool
	Methods   []*MethodDecl
	Constants []*ConstantDecl
	// Nested type definitions inside this interface.
	NestedTypes []Definition
	// ServerBackend is the backend serving the interface ("java",
	// "native" or empty for unknown); it is not part of AIDL syntax and
	// comes from the interface spec.
	ServerBackend string
}

func (*InterfaceDecl) definitionNode() {}

// GetName returns the interface name.
func (d *InterfaceDecl) GetName() string {
	return d.IntfName
}

// GetAnnotations returns the annotations on this interface.
func (d *InterfaceDecl) GetAnnotations() []*Annotation {
	return d.Annots
}
