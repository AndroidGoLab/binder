package view

import (
	"context"
	"testing"

	ostypes "github.com/AndroidGoLab/binder/android/os/types"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// windowCallbackReceiver records the callback and the arguments after it.
//
// Example: a Binder callback cannot consume scaleUp or displayId.
type windowCallbackReceiver struct {
	IWindowManager
	callback ostypes.IRemoteCallback
	scaleUp bool
	displayID int32
}

// OverridePendingAppTransitionMultiThumbFuture captures the decoded arguments.
//
// Example: the display id is preserved when a remote callback is present.
func (r *windowCallbackReceiver) OverridePendingAppTransitionMultiThumbFuture(
	_ context.Context,
	_ IAppTransitionAnimationSpecsFuture,
	callback ostypes.IRemoteCallback,
	scaleUp bool,
	displayID int32,
) error {
	r.callback, r.scaleUp, r.displayID = callback, scaleUp, displayID
	return nil
}

// TestWindowCallbackConsumesBinderBeforeScalars exercises the generated stub.
//
// Example: a remote callback with handle 42 is followed by true and display 71.
func TestWindowCallbackConsumesBinderBeforeScalars(t *testing.T) {
	t.Parallel()
	receiver := &windowCallbackReceiver{}
	stub := &WindowManagerStub{Impl: receiver}
	data := parcel.New()
	defer
	// Release the test-owned parcel without hiding an earlier failure.
	//
	// Example: still report close failure after a failed wire assertion.
	func() {
		if err := data.Recycle(); err != nil {
			t.Errorf("recycling window callback request parcel: %v", err)
		}
	}()
	data.WriteInterfaceToken(DescriptorIWindowManager)
	data.WriteNullStrongBinder()
	data.WriteStrongBinder(42)
	data.WriteBool(true)
	data.WriteInt32(71)
	reply, err := stub.OnTransaction(context.Background(), TransactionIWindowManagerOverridePendingAppTransitionMultiThumbFuture, data)
	require.NoError(t, err)
	defer
	// Release the test-owned parcel without hiding an earlier failure.
	//
	// Example: still report close failure after a failed wire assertion.
	func() {
		if err := reply.Recycle(); err != nil {
			t.Errorf("recycling window callback reply parcel: %v", err)
		}
	}()
	require.NoError(t, binder.ReadStatus(reply))
	require.NotNil(t, receiver.callback)
	require.EqualValues(t, 42, receiver.callback.AsBinder().Handle())
	require.True(t, receiver.scaleUp)
	require.EqualValues(t, 71, receiver.displayID)
}
