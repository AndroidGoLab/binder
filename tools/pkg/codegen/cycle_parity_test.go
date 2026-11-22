package codegen

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCycleParityRejectsOmittedWireSlot checks that an omitted operation cannot pass.
//
// Example: changing a package name is safe, but skipping a scalar write is not.
func TestCycleParityRejectsOmittedWireSlot(t *testing.T) {
	t.Parallel()
	const owner = `package owner
 type Value struct { N int32 }
 func (s *Value) MarshalParcel(p *Parcel) error { p.WriteInt32(s.N); return nil }
 `
	copy := strings.Replace(owner, "package owner", "package types", 1)
	require.NoError(t, verifyCycleParity([]byte(owner), []byte(copy)))
	omitted := strings.Replace(copy, "p.WriteInt32(s.N); ", "", 1)
	require.Error(t, verifyCycleParity([]byte(owner), []byte(omitted)))
}

// TestCycleParityRejectsNonTerminatingGuard checks that a blocked slot fails closed.
//
// Example: inverting the error check must not let encoding continue.
func TestCycleParityRejectsNonTerminatingGuard(t *testing.T) {
	t.Parallel()
	const owner = `package owner
import wire "example.org/parcel"
type Value struct {}
func (s *Value) MarshalParcel(p *wire.Parcel) error {
 if e := fmt.Errorf("owner.Child Value.Child: %w", wire.ErrIncompleteCodec); e != nil { return e }
 return nil
}`
	copy := strings.ReplaceAll(owner, "wire", "parcel")
	require.NoError(t, verifyCycleParity([]byte(owner), []byte(copy)))
	inverted := strings.Replace(copy, "e != nil", "e == nil", 1)
	require.Error(t, verifyCycleParity([]byte(owner), []byte(inverted)))
	swallowed := strings.Replace(copy, "return e", "return nil", 1)
	require.Error(t, verifyCycleParity([]byte(owner), []byte(swallowed)))
	moved := strings.Replace(copy, "if e :=", "p.WriteInt32(1); if e :=", 1)
	require.Error(t, verifyCycleParity([]byte(owner), []byte(moved)))
	require.ErrorContains(t, verifyCycleParity([]byte(owner), []byte("not Go")), "cycle copy")
}
