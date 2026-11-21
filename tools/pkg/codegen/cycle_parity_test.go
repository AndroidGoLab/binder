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
	require.NoError(t, verifyCycleParity([]byte(owner), []byte(copy), nil))
	omitted := strings.Replace(copy, "p.WriteInt32(s.N); ", "", 1)
	require.Error(t, verifyCycleParity([]byte(owner), []byte(omitted), nil))
}
