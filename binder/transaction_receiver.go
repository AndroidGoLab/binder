package binder

import (
	"context"

	"github.com/AndroidGoLab/binder/parcel"
)

// TransactionReceiver processes incoming binder transactions.
// Implemented by generated Stub types that dispatch transaction
// codes to typed Go interface methods.
//
// Example: dispatch a service request to a generated AIDL stub.
type TransactionReceiver interface {
	// Descriptor returns the AIDL interface descriptor (e.g.
	// "android.frameworks.cameraservice.device.ICameraDeviceCallback").
	// The binder driver queries this via INTERFACE_TRANSACTION to
	// verify the remote binder's class.
	//
	// Example: answer a descriptor query before dispatching an AIDL method.
	Descriptor() string

	// OnTransaction decodes and handles a numeric service call.
	//
	// Example: dispatch a generated Ping method by its compiled transaction code.
	OnTransaction(
		ctx context.Context,
		code TransactionCode,
		data *parcel.Parcel,
	) (*parcel.Parcel, error)
}

// DispatchTransaction answers Binder-level reserved codes before invoking AIDL.
//
// Example: query the descriptor with an empty parcel through either dispatch path.
func DispatchTransaction(
	ctx context.Context,
	receiver TransactionReceiver,
	code TransactionCode,
	flags TransactionFlags,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	if code <= LastCallTransaction {
		return receiver.OnTransaction(ctx, code, data)
	}
	if flags&FlagOneway != 0 {
		return nil, nil
	}
	reply := parcel.New()
	if code == InterfaceTransaction {
		reply.WriteString16(receiver.Descriptor())
	}
	return reply, nil
}
