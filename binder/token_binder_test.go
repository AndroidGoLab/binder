package binder

import (
	"context"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/parcel"

	aidlerrors "github.com/AndroidGoLab/binder/errors"
)

// statusTransport answers every transaction with one native status.
type statusTransport struct {
	VersionAwareTransport
	status int32
}

func (t statusTransport) Transact(context.Context, uint32, TransactionCode, TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error) {
	return nil, &aidlerrors.TransactionStatusError{Code: t.status}
}

// TestUnknownTransactionAtCaller checks a remote UNKNOWN_TRANSACTION status
// surfaces as ErrUnknownTransaction, and other statuses do not.
func TestUnknownTransactionAtCaller(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, err := NewProxyBinder(statusTransport{status: StatusUnknownTransaction}, CallerIdentity{}, 1).Transact(ctx, FirstCallTransaction, 0, parcel.New())
	if !errors.Is(err, ErrUnknownTransaction) {
		t.Fatalf("UNKNOWN_TRANSACTION status: err %v, want ErrUnknownTransaction", err)
	}
	var status *aidlerrors.TransactionStatusError
	if !errors.As(err, &status) || status.Code != StatusUnknownTransaction {
		t.Fatalf("status not preserved: %v", err)
	}
	_, err = NewProxyBinder(statusTransport{status: -32}, CallerIdentity{}, 1).Transact(ctx, FirstCallTransaction, 0, parcel.New())
	if err == nil || errors.Is(err, ErrUnknownTransaction) {
		t.Fatalf("DEAD_OBJECT-like status: err %v, want a non-unknown error", err)
	}
}

// TestTokenBinderRejectsEveryCode checks a token answers every code as unknown.
func TestTokenBinderRejectsEveryCode(t *testing.T) {
	t.Parallel()
	token := NewTokenBinder("test.token")
	if got := token.Receiver.Descriptor(); got != "test.token" {
		t.Fatalf("descriptor %q", got)
	}
	for _, code := range []TransactionCode{FirstCallTransaction, LastCallTransaction} {
		reply, err := token.Receiver.OnTransaction(context.Background(), code, parcel.New())
		if reply != nil || !errors.Is(err, ErrUnknownTransaction) {
			t.Fatalf("code %d: reply %v, err %v; want ErrUnknownTransaction", code, reply, err)
		}
	}
}
