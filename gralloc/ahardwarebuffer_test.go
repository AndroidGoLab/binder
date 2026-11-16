package gralloc

import (
	"encoding/binary"
	"errors"
	"testing"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// testNativeBuffer simulates failed unlock for shared-owner tests.
//
// Example: keep a buffer locked until a later retry succeeds.
type testNativeBuffer struct {
	locked      bool
	unlockFails bool
	closed      bool
	fds         []int32
	closeErr    error
}

// copyInto simulates a CPU read followed by unlock.
func (n *testNativeBuffer) copyInto([]byte) error {
	n.locked = true
	if n.unlockFails {
		return errors.New("unlock failed")
	}
	n.locked = false
	return nil
}

// finish simulates retrying an outstanding unlock.
func (n *testNativeBuffer) finish() error {
	if n.locked && n.unlockFails {
		return errors.New("unlock failed")
	}
	n.locked = false
	return nil
}

// close refuses to release a buffer whose unlock still fails.
//
// Example: preserve ownership until unlock succeeds, then report terminal cleanup errors.
func (n *testNativeBuffer) close() (bool, error) {
	if n.closed {
		return true, nil
	}
	if err := n.finish(); err != nil {
		return false, err
	}
	n.closed = true
	for i := range n.fds {
		n.fds[i] = -1
	}
	return true, n.closeErr
}

// flattened supplies empty test metadata.
func (n *testNativeBuffer) flattened() []byte { return nil }

// TestNativeBufferOwnership verifies failed unlock blocks release across copies.
//
// Example: retry a failed unlock without losing descriptor ownership.
func TestNativeBufferOwnership(t *testing.T) {
	t.Parallel()
	fds := []int32{42}
	native := &testNativeBuffer{unlockFails: true, fds: fds}
	b := &Buffer{native: native, owner: &bufferOwner{}, Handle: common.NativeHandle{Fds: fds}}
	copyOfBuffer := *b
	require.Error(t, CopyRGBAInto(b, make([]byte, 4)))
	require.Error(t, copyOfBuffer.FinishCPUAccess())
	require.Error(t, b.Close())
	require.False(t, native.closed)
	require.Equal(t, []int32{42}, b.Handle.Fds)
	native.unlockFails = false
	require.NoError(t, copyOfBuffer.FinishCPUAccess())
	require.NoError(t, b.Close())
	require.True(t, native.closed)
	require.Equal(t, []int32{-1}, copyOfBuffer.Handle.Fds)
}

// TestNativeCloseUsesOwnerSlots checks that a closing view cannot choose which
// native descriptor slots are invalidated.
//
// Example: replacing the view leaves the replacement untouched.
func TestNativeCloseUsesOwnerSlots(t *testing.T) {
	t.Parallel()
	for _, replace := range []bool{false, true} {
		t.Run(map[bool]string{false: "resliced", true: "replaced"}[replace], // Exercise each independent view mutation.
			//
			// Example: discard the closing copy's slice header.
			func(t *testing.T) {
				fds := []int32{42, 43}
				native := &testNativeBuffer{fds: fds, closeErr: unix.EBADF}
				b := &Buffer{native: native, owner: &bufferOwner{}, Handle: common.NativeHandle{Fds: fds}}
				alias := *b
				replacement := []int32{99}
				if replace {
					b.Handle.Fds = replacement
				} else {
					b.Handle.Fds = b.Handle.Fds[:0]
				}
				require.ErrorIs(t, b.Close(), unix.EBADF)
				require.Empty(t, b.Handle.Fds)
				require.Equal(t, []int32{-1, -1}, alias.Handle.Fds)
				require.Equal(t, []int32{99}, replacement)
				require.NoError(t, alias.Close())
			})
	}
}

// TestFlattenedMetadataValidation checks native metadata counts and payload.
func TestFlattenedMetadataValidation(t *testing.T) {
	d := ahbMetadata{width: 16, height: 8, layers: 1, format: 1, usage: 0xb03, stride: 32}
	raw := make([]byte, 56)
	words := []uint32{0x47423031, 16, 8, 32, 1, 1, 0xb03, 123, 456, 7, 1, 1, 0, 999}
	for i, v := range words {
		binary.LittleEndian.PutUint32(raw[i*4:], v)
	}
	ints, err := validateAHBMetadata(raw, d, 1)
	if err != nil || len(ints) != 1 || ints[0] != 999 {
		t.Fatal(ints, err)
	}
	binary.LittleEndian.PutUint32(raw[40:], 2)
	if _, err := validateAHBMetadata(raw, d, 1); err == nil {
		t.Fatal("accepted mismatched fd count")
	}
}
