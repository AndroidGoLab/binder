package spec

import (
	"fmt"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"gopkg.in/yaml.v3"
)

// TypeRef describes a type reference in the spec. It captures both
// simple types (int32, bool, String16) and complex types (arrays,
// generics, nullable).
type TypeRef struct {
	// Name preserves the source spelling; legacy specs may contain qualified names.
	// Arrays and generic arguments retain their element spelling recursively.
	Name string `yaml:"name"`

	// Binding preserves canonical or contextual-unresolved identity; nil means legacy.
	Binding *parser.TypeBinding `yaml:"binding,omitempty"`

	// IsArray indicates T[] (variable-length array).
	IsArray bool `yaml:"is_array,omitempty"`

	// FixedSize is the array dimension for fixed-size arrays (e.g., "128"
	// for byte[128]). Empty for variable-length arrays.
	FixedSize string `yaml:"fixed_size,omitempty"`

	// IsNullable indicates the @nullable annotation.
	IsNullable bool `yaml:"is_nullable,omitempty"`

	// Annotations holds type-level annotation names beyond @nullable
	// (e.g., "utf8InCpp"). The @nullable annotation is NOT included
	// here — it is represented by IsNullable.
	Annotations []string `yaml:"annotations,omitempty"`

	// TypeArgs holds generic type arguments (e.g., List<T> → TypeArgs=[T]).
	TypeArgs []TypeRef `yaml:"type_args,omitempty"`
}

// UnmarshalYAML distinguishes absent legacy metadata from an invalid null binding.
//
// Example: binding: null is rejected instead of silently becoming legacy input.
func (t *TypeRef) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == "binding" && node.Content[i+1].Tag == "!!null" {
				return fmt.Errorf("type binding cannot be null")
			}
		}
	}
	type typeRef TypeRef
	var decoded typeRef
	if err := node.Decode(&decoded); err != nil {
		return err
	}
	*t = TypeRef(decoded)
	return nil
}

// EqualIdentity compares canonical identities recursively, excluding qualifiers.
//
// Example: differently spelled imports of the same type compare equal.
func (t TypeRef) EqualIdentity(other TypeRef) (bool, error) {
	if err := t.validateIdentity(); err != nil {
		return false, err
	}
	if err := other.validateIdentity(); err != nil {
		return false, err
	}
	return t.equalIdentity(other), nil
}

// EqualOccurrence compares canonical identity and recursive array dimensions.
//
// Example: int and int[] identify the same element type but differ on the wire.
func (t TypeRef) EqualOccurrence(other TypeRef) (bool, error) {
	equal, err := t.EqualIdentity(other)
	if err != nil || !equal {
		return equal, err
	}
	return t.equalOccurrenceShape(other), nil
}

// equalOccurrenceShape compares array dimensions throughout generic arguments.
//
// Example: List<int[]> differs from List<int>.
func (t TypeRef) equalOccurrenceShape(other TypeRef) bool {
	if t.IsArray != other.IsArray || t.FixedSize != other.FixedSize {
		return false
	}
	for i := range t.TypeArgs {
		if !t.TypeArgs[i].equalOccurrenceShape(other.TypeArgs[i]) {
			return false
		}
	}
	return true
}

// validateIdentity checks every component before a comparison is made.
//
// Example: an unresolved generic argument cannot imply a type change.
func (t TypeRef) validateIdentity() error {
	switch {
	case t.Binding == nil:
		if parser.BuiltinTypeIdentity(t.Name) == "" {
			return fmt.Errorf("type %q has no established identity; regenerate the spec from AIDL", t.Name)
		}
	default:
		if err := t.Binding.Validate(); err != nil {
			return fmt.Errorf("type %q has invalid binding: %w", t.Name, err)
		}
		if t.Binding.Unresolved {
			return fmt.Errorf("type %q has no established identity; regenerate the spec from AIDL", t.Name)
		}
	}
	for _, arg := range t.TypeArgs {
		if err := arg.validateIdentity(); err != nil {
			return err
		}
	}
	return nil
}

// equalIdentity compares previously validated type identities.
//
// Example: two references bound to different imports are unequal.
func (t TypeRef) equalIdentity(other TypeRef) bool {
	name, otherName := t.Name, other.Name
	if t.Binding != nil {
		name = t.Binding.Canonical
	}
	if other.Binding != nil {
		otherName = other.Binding.Canonical
	}
	if builtin := parser.BuiltinTypeIdentity(name); builtin != "" {
		name = builtin
	}
	if builtin := parser.BuiltinTypeIdentity(otherName); builtin != "" {
		otherName = builtin
	}
	if name != otherName || len(t.TypeArgs) != len(other.TypeArgs) {
		return false
	}
	for i := range t.TypeArgs {
		if !t.TypeArgs[i].equalIdentity(other.TypeArgs[i]) {
			return false
		}
	}
	return true
}
