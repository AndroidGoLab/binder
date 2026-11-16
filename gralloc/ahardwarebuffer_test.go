package gralloc

import (
	"encoding/binary"
	"errors"
	"testing"

	common "github.com/AndroidGoLab/binder/android/hardware/common"
	"golang.org/x/sys/unix"
)

// testNativeBuffer simulates failed unlock for shared-owner tests.
//
// Example: keep a buffer locked until a later retry succeeds.
type testNativeBuffer struct {
	locked      bool
	unlockFails bool
	closed      bool
	closeFD     int32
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
func (n *testNativeBuffer) close() (bool, error) {
	if n.closed {
		return true, nil
	}
	if err := n.finish(); err != nil {
		return false, err
	}
	n.closed = true
	if n.closeErr != nil {
		if err := unix.Close(int(n.closeFD)); err != nil {
			return true, err
		}
		return true, n.closeErr
	}
	return true, nil
}

// flattened supplies empty test metadata.
func (n *testNativeBuffer) flattened() []byte { return nil }

// TestNativeBufferOwnership verifies failed unlock blocks release across copies.
func TestNativeBufferOwnership(t *testing.T) {
	native := &testNativeBuffer{unlockFails: true}
	b := &Buffer{native: native, Handle: common.NativeHandle{Fds: []int32{42}}}
	copyOfBuffer := *b
	if err := CopyRGBAInto(b, make([]byte, 4)); err == nil {
		t.Fatal("failed unlock must be returned")
	}
	if err := copyOfBuffer.FinishCPUAccess(); err == nil {
		t.Fatal("failed unlock must prevent release")
	}
	if err := b.Close(); err == nil || native.closed {
		t.Fatal("locked allocation was closed")
	}
	if len(b.Handle.Fds) != 1 || b.Handle.Fds[0] != 42 {
		t.Fatalf("failed release invalidated descriptors: %v", b.Handle.Fds)
	}
	native.unlockFails = false
	if err := copyOfBuffer.FinishCPUAccess(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil || !native.closed {
		t.Fatal("unlocked allocation not closed", err)
	}
}

// TestNativeCloseDescriptorErrorInvalidatesAliases checks that a terminal
// descriptor error does not leave a copied handle pointing at released FDs.
//
// Example: retrying close cannot close an unrelated reused descriptor.
func TestNativeCloseDescriptorErrorInvalidatesAliases(t *testing.T) {
	t.Parallel()
	fds := make([]int, 2)
	err := unix.Pipe2(fds, unix.O_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[1])
	native := &testNativeBuffer{closeFD: int32(fds[0]), closeErr: unix.EBADF}
	b := &Buffer{native: native, Handle: common.NativeHandle{Fds: []int32{int32(fds[0])}}}
	alias := *b
	if err := b.Close(); !errors.Is(err, unix.EBADF) {
		t.Fatalf("close error: %v", err)
	}
	if len(b.Handle.Fds) != 0 || alias.Handle.Fds[0] != -1 {
		t.Fatalf("released descriptors remain visible: %v, %v", b.Handle.Fds, alias.Handle.Fds)
	}
	reused, err := unix.Dup(fds[1])
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(reused)
	if err := alias.Close(); err != nil {
		t.Fatalf("retry close: %v", err)
	}
	if _, err := unix.FcntlInt(uintptr(reused), unix.F_GETFD, 0); err != nil {
		t.Fatalf("retry closed unrelated descriptor: %v", err)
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
