package testutil

import (
	"context"

	"github.com/AndroidGoLab/binder/binder"
	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/parcel"
)

// MockBinder is a test double for binder.IBinder that returns a
// SecurityException reply from every Transact call. This allows
// testing generated proxy methods without a real binder driver.
type MockBinder struct{}

var _ binder.IBinder = (*MockBinder)(nil)

// NewMockBinder creates a new MockBinder.
func NewMockBinder() *MockBinder {
	return &MockBinder{}
}

// Transact returns a reply parcel containing a SecurityException status.
func (m *MockBinder) Transact(
	_ context.Context,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	reply := parcel.New()
	binder.WriteStatus(reply, &aidlerrors.StatusError{
		Exception: aidlerrors.ExceptionSecurity,
		Message:   "mock: permission denied",
	})
	reply.SetPosition(0)
	return reply, nil
}

// ResolveCode always returns FirstCallTransaction for the mock.
// The mock doesn't care about transaction codes — it returns
// SecurityException regardless.
func (m *MockBinder) ResolveCode(
	_ context.Context,
	_ string,
	_ string,
) (binder.TransactionCode, error) {
	return binder.FirstCallTransaction, nil
}

// LinkToDeath is a no-op for the mock.
func (m *MockBinder) LinkToDeath(
	_ context.Context,
	_ binder.DeathRecipient,
) error {
	return nil
}

// UnlinkToDeath is a no-op for the mock.
func (m *MockBinder) UnlinkToDeath(
	_ context.Context,
	_ binder.DeathRecipient,
) error {
	return nil
}

// IsAlive always returns true for the mock.
func (m *MockBinder) IsAlive(_ context.Context) bool {
	return true
}

// Handle returns a fixed handle value of 42.
func (m *MockBinder) Handle() uint32 {
	return 42
}

// Cookie returns 0 (mock has no local binder cookie).
func (m *MockBinder) Cookie() uintptr {
	return 0
}

// Transport returns nil since there is no underlying transport.
func (m *MockBinder) Transport() binder.VersionAwareTransport {
	return nil
}

// Identity returns a zero-value CallerIdentity since
// the mock has no real caller.
func (m *MockBinder) Identity() binder.CallerIdentity {
	return binder.CallerIdentity{}
}

func (t *MockBinder) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	code, err := t.ResolveCode(ctx, string(descriptor), string(method))
	if err != nil {
		return binder.MethodMetadata{}, err
	}
	return binder.MethodMetadata{Code: code}, nil
}
