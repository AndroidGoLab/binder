package parser

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// TypeBinding records the identity established for a source type reference.
// A nil binding denotes legacy input; unresolved and canonical states are disjoint.
// Package and Type are either both absent or together identify the exact boundary.
//
// Example: first.Outer.Item has package first and type Outer.Item.
type TypeBinding struct {
	Canonical  string `yaml:"canonical,omitempty"`
	Package    string `yaml:"package,omitempty"`
	Type       string `yaml:"type,omitempty"`
	Unresolved bool   `yaml:"unresolved,omitempty"`
}

// BuiltinTypeIdentity maps exact builtin spellings to their canonical tokens.
//
// Example: java.util.List and List both identify the List builtin.
func BuiltinTypeIdentity(name string) string {
	switch name {
	case "void", "boolean", "byte", "char", "int", "long", "float", "double", "String", "CharSequence", "IBinder", "FileDescriptor", "ParcelFileDescriptor", "ParcelableHolder", "List", "Map":
		return name
	case "java.util.List":
		return "List"
	case "java.util.Map":
		return "Map"
	case "android.os.ParcelFileDescriptor":
		return "ParcelFileDescriptor"
	default:
		return ""
	}
}

// UnmarshalYAML rejects contradictory or incomplete serialized bindings.
//
// Example: an unresolved reference cannot also name a canonical type.
func (b *TypeBinding) UnmarshalYAML(node *yaml.Node) error {
	type binding TypeBinding
	var decoded binding
	if err := node.Decode(&decoded); err != nil {
		return err
	}
	value := TypeBinding(decoded)
	if err := value.Validate(); err != nil {
		return err
	}
	*b = value
	return nil
}

// MarshalYAML rejects invalid states before writing a spec.
//
// Example: an empty binding cannot be serialized as a legacy reference.
func (b TypeBinding) MarshalYAML() (any, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	type binding TypeBinding
	return binding(b), nil
}

// Validate checks that a binding represents one unambiguous state.
//
// Example: a known package must be paired with its relative type name.
func (b TypeBinding) Validate() error {
	if b.Unresolved {
		if b.Canonical != "" || b.Package != "" || b.Type != "" {
			return fmt.Errorf("unresolved type binding contains identity")
		}
		return nil
	}
	if b.Canonical == "" {
		return fmt.Errorf("type binding has no identity")
	}
	if BuiltinTypeIdentity(b.Canonical) == "" && !strings.Contains(b.Canonical, ".") {
		return fmt.Errorf("type binding %q is not a qualified identity", b.Canonical)
	}
	if (b.Package == "") != (b.Type == "") {
		return fmt.Errorf("type binding has incomplete package/type boundary")
	}
	if b.Package != "" && b.Package+"."+b.Type != b.Canonical {
		return fmt.Errorf("type binding boundary does not match %q", b.Canonical)
	}
	return nil
}
