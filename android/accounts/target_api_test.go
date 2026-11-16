package accounts

import (
	"context"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/tools/pkg/testutil"
)

// accountTargetTransport supplies the target version for a test connection.
//
// Example: describe an API 36 peer independently of the host.
type accountTargetTransport struct {
	binder.VersionAwareTransport
	api int
}

// APILevel returns the test connection's Android API level.
//
// Example: select the list layout used by the target.
func (t accountTargetTransport) APILevel() int { return t.api }

// ProtocolCapabilities returns the target snapshot for this test connection.
//
// Example: expose API 36 independently of the host.
func (t accountTargetTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{APILevel: t.api}
}

// ResolveMethodSignature reports that the test peer has no signature metadata.
//
// Example: let the generated proxy use its compiled signature.
func (t accountTargetTransport) ResolveMethodSignature(
	_ context.Context,
	_ string,
	_ string,
) []string {
	return nil
}

// accountTargetBinder returns a typed list encoded by its target peer.
//
// Example: exercise the generated account manager proxy without a device.
type accountTargetBinder struct {
	*testutil.MockBinder
	api  int
	data []byte
}

// Transport exposes the test connection's target version.
//
// Example: let the proxy discover the reply's wire profile.
func (b *accountTargetBinder) Transport() binder.VersionAwareTransport {
	return accountTargetTransport{api: b.api}
}

// Transact returns a successful account list in the target's wire format.
//
// Example: return an account without an extra list envelope.
func (b *accountTargetBinder) Transact(
	_ context.Context,
	_ binder.TransactionCode,
	_ binder.TransactionFlags,
	_ *parcel.Parcel,
) (*parcel.Parcel, error) {
	return parcel.FromBytes(b.data), nil
}

// accountListFixture returns source-derived Android account-list reply bytes.
//
// Example: decode without using the Go marshaler as the test oracle.
func accountListFixture() []byte {
	// Parcel.writeTypedList writes count and presence before Account's body.
	// Account.writeToParcel writes name, type, then accessId.
	// https://android.googlesource.com/platform/frameworks/base/+/android-16.0.0_r1/core/java/android/os/Parcel.java
	// https://android.googlesource.com/platform/frameworks/base/+/android-16.0.0_r1/core/java/android/accounts/Account.java
	// These source-derived bytes are not a device capture.
	return []byte{
		0, 0, 0, 0, // successful status
		1, 0, 0, 0, // list count
		1, 0, 0, 0, // present
		3, 0, 0, 0, 'A', 0, 0x3d, 0xd8, 0, 0xde, 0, 0,
		1, 0, 0, 0, 't', 0, 0, 0,
		2, 0, 0, 0, 'i', 0, 'd', 0, 0, 0, 0, 0,
	}
}

// TestAccountManagerTargetTypedList checks a generated non-native list consumer.
//
// Example: API 34 and API 36 peers can be queried in either order.
func TestAccountManagerTargetTypedList(t *testing.T) {
	t.Parallel()
	for _, order := range [][3]int{{34, 36, 0}, {36, 34, 0}} {
		for _, api := range order {
			remote := &accountTargetBinder{MockBinder: testutil.NewMockBinder(), api: api, data: accountListFixture()}
			accounts, err := NewAccountManagerProxy(remote).GetAccountsForPackage(context.Background(), "example", 1)
			if err != nil {
				t.Fatalf("order %v API %d: %v", order, api, err)
			}
			if len(accounts) != 1 || accounts[0] != (Account{Name: "A😀", Type: "t", AccessId: "id"}) {
				t.Fatalf("order %v API %d: accounts = %#v", order, api, accounts)
			}
		}
	}
}

// TestAccountManagerRejectsTruncatedTypedList checks malformed list bodies.
//
// Example: a peer drops the last byte of an account reply.
func TestAccountManagerRejectsTruncatedTypedList(t *testing.T) {
	t.Parallel()
	fixture := accountListFixture()
	for _, api := range []int{0, 34, 36} {
		for _, length := range []int{6, 10, len(fixture) - 1} {
			remote := &accountTargetBinder{MockBinder: testutil.NewMockBinder(), api: api, data: fixture[:length]}
			if _, err := NewAccountManagerProxy(remote).GetAccountsForPackage(context.Background(), "example", 1); err == nil {
				t.Fatalf("API %d: truncated reply of length %d accepted", api, length)
			}
		}
	}
}

// TestAccountManagerTypedListNullAndAdjacent checks list element boundaries.
//
// Example: decode a null element followed by two accounts.
func TestAccountManagerTypedListNullAndAdjacent(t *testing.T) {
	t.Parallel()
	fixture := accountListFixture()
	body := fixture[8:]
	adjacent := []byte{0, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0}
	adjacent = append(adjacent, body...)
	adjacent = append(adjacent, body...)
	// Replace the last account's accessId with Android's null string marker.
	adjacent = append(adjacent[:len(adjacent)-12], 0xff, 0xff, 0xff, 0xff)
	for _, api := range []int{0, 34, 36} {
		remote := &accountTargetBinder{MockBinder: testutil.NewMockBinder(), api: api, data: adjacent}
		got, err := NewAccountManagerProxy(remote).GetAccountsForPackage(context.Background(), "example", 1)
		if err != nil {
			t.Fatalf("API %d: %v", api, err)
		}
		want := []Account{{}, {Name: "A😀", Type: "t", AccessId: "id"}, {Name: "A😀", Type: "t"}}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Fatalf("API %d: accounts = %#v", api, got)
		}
		remote.data = []byte{0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff}
		got, err = NewAccountManagerProxy(remote).GetAccountsForPackage(context.Background(), "example", 1)
		if err != nil || got != nil {
			t.Fatalf("API %d: null list = %#v, error = %v", api, got, err)
		}
	}
}
