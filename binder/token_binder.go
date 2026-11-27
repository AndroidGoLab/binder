package binder

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/parcel"
)

// StatusUnknownTransaction is libbinder's UNKNOWN_TRANSACTION status
// (-EBADMSG), which a service returns for a transaction code it does not
// implement, as Binder.onTransact does when it returns false.
//
// Example: the kernel delivers it to the caller as a TF_STATUS_CODE reply.
const StatusUnknownTransaction int32 = -74

// ErrUnknownTransaction reports a transaction code the receiving object does
// not implement. A receiver returns it to make the dispatcher answer with
// StatusUnknownTransaction; callers see it when the remote answers so.
//
// Example: errors.Is(err, binder.ErrUnknownTransaction).
var ErrUnknownTransaction = errors.New("binder: unknown transaction")

// NewTokenBinder returns a local binder object that only identifies its
// owner to a remote service (for example the client token of
// getContentProviderExternal); every transaction on it is unknown.
//
// Example: token := binder.NewTokenBinder("binder.settings.token").
func NewTokenBinder(descriptor string) *StubBinder {
	return NewStubBinder(tokenReceiver(descriptor))
}

// tokenReceiver is a token binder's receiver: it has a descriptor and no methods.
//
// Example: tokenReceiver("binder.settings.token").
type tokenReceiver string

// Descriptor returns the token's interface descriptor.
//
// Example: INTERFACE_TRANSACTION on the token reports it.
func (r tokenReceiver) Descriptor() string { return string(r) }

// OnTransaction rejects every code with ErrUnknownTransaction.
//
// Example: a service transacting code 1 on the token gets UNKNOWN_TRANSACTION.
func (r tokenReceiver) OnTransaction(
	_ context.Context,
	code TransactionCode,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	return nil, fmt.Errorf("%w: code %d on token %s", ErrUnknownTransaction, code, string(r))
}
