//go:build linux

package versionaware_test

import (
	"strings"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/gralloc/hidlmapper"
	"github.com/AndroidGoLab/binder/hwparcel"
	"github.com/AndroidGoLab/binder/hwservicemanager"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// TestPingPreservesTransportClassification checks both liveness outcomes with discarded replies.
//
// Example: failed FD disposal must not mark a live endpoint dead or hide a failed ping.
func TestPingPreservesTransportClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		primary error
	}{
		{name: "live"},
		{name: "dead", primary: &aidlerrors.TransactionError{Code: aidlerrors.TransactionErrorDeadObject}},
	} {
		t.Run(tc.name,
			// Return a disposable reply for each ping outcome.
			//
			// Example: a transport may supply a distinct reply even on failure.
			func(t *testing.T) {
				ctx, logOutput := cleanupLogContext(t)
				fd, _ := readPipeDescriptor(t)
				wire := parcel.New()
				wire.WriteFileDescriptor(fd)
				if tc.primary == nil {
					wire.WriteFileDescriptor(closedDescriptor)
				}
				tr := &lifecycleTransport{
					// Return the parcel only for the expected ping request.
					//
					// Example: liveness classification is not a second transaction.
					reply: func(handle uint32, code binder.TransactionCode, flags binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
						require.Equal(t, lifecycleHandle, handle)
						require.Equal(t, binder.PingTransaction, code)
						require.Zero(t, flags)
						require.Empty(t, p.Data())
						return receivedReply(wire), tc.primary
					},
				}
				alive := binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle).IsAlive(ctx)
				require.Equal(t, tc.primary == nil, alive)
				require.Equal(t, 1, tr.sent)
				requireClosedDescriptor(t, fd)
				if tc.primary == nil {
					requireCleanupDiagnostic(t, logOutput, "ping", "IsAlive")
				}
			},
		)
	}
}

// TestLegacyListDisposesRepliesWithoutChangingTermination checks indexed Android 10 listing.
//
// Example: native -1 ends enumeration, while native -13 still fails with no published partial list.
func TestLegacyListDisposesRepliesWithoutChangingTermination(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		code int32
	}{
		{name: "terminal status", code: -1},
		{name: "other native status", code: -13},
	} {
		t.Run(tc.name,
			// Return a valid indexed name, then a native status and a distinct reply.
			//
			// Example: cleanup does not change successful earlier entries or the terminal classification.
			func(t *testing.T) {
				ctx, logOutput := cleanupLogContext(t)
				entryFD, _ := readPipeDescriptor(t)
				terminalFD, _ := readPipeDescriptor(t)
				terminal := &aidlerrors.TransactionStatusError{Code: tc.code}
				tr := &lifecycleTransport{apiLevel: binder.APILevelAndroid10}
				// Simulate the native service manager's success followed by status.
				//
				// Example: dispose of the first reply before asking for the next index.
				tr.reply = func(handle uint32, code binder.TransactionCode, flags binder.TransactionFlags, _ *parcel.Parcel) (*parcel.Parcel, error) {
					require.Zero(t, handle)
					require.Equal(t, binder.FirstCallTransaction+3, code)
					require.Equal(t, binder.FlagAcceptFDs, flags)
					wire := parcel.New()
					if tr.sent == 1 {
						wire.WriteString16("activity")
						wire.WriteFileDescriptor(entryFD)
						wire.WriteFileDescriptor(closedDescriptor)
						return receivedReply(wire), nil
					}
					require.Equal(t, 2, tr.sent)
					requireClosedDescriptor(t, entryFD)
					wire.WriteFileDescriptor(terminalFD)
					return receivedReply(wire), terminal
				}
				names, err := servicemanager.New(tr).ListServices(ctx)
				if tc.code == -1 {
					require.NoError(t, err)
					require.Equal(t, []servicemanager.ServiceName{"activity"}, names)
				} else {
					require.ErrorIs(t, err, terminal)
					require.Nil(t, names)
				}
				require.Equal(t, 2, tr.sent)
				requireClosedDescriptor(t, terminalFD)
				requireCleanupDiagnostic(t, logOutput, "ListService")
			},
		)
	}
}

// TestHIDLTransactDisposesErrorReply verifies cleanup when the raw HIDL caller cannot receive it.
//
// Example: preserve the transport error and the failure to close an unread reply FD.
func TestHIDLTransactDisposesErrorReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		closeFails bool
	}{
		{name: "primary only"},
		{name: "primary with cleanup error", closeFails: true},
	} {
		t.Run(tc.name,
			// Inject a transport failure with a still-owned reply.
			//
			// Example: returning nil from TransactHidl transfers no reply ownership to its caller.
			func(t *testing.T) {
				fd, _ := readPipeDescriptor(t)
				wire := parcel.New()
				wire.WriteFileDescriptor(fd)
				if tc.closeFails {
					wire.WriteFileDescriptor(closedDescriptor)
				}
				primary := &aidlerrors.TransactionError{Code: aidlerrors.TransactionErrorDeadObject}
				tr := &lifecycleTransport{
					// Check the raw flags and supply a distinct failed reply.
					//
					// Example: HIDL still advertises acceptance of received FDs.
					reply: func(handle uint32, code binder.TransactionCode, flags binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
						require.Equal(t, lifecycleHandle, handle)
						require.Equal(t, lifecycleCode, code)
						require.Equal(t, binder.FlagAcceptFDs, flags)
						require.NotEmpty(t, p.Data())
						return receivedReply(wire), primary
					},
				}
				request := hwparcel.New()
				request.WriteInterfaceToken("test.hidl@1.0::ITest")
				request.WriteHidlString("retained scatter-gather payload")
				reply, err := hwservicemanager.TransactHidl(t.Context(), tr, lifecycleHandle, lifecycleCode, request)
				require.Nil(t, reply)
				if tc.closeFails {
					require.ErrorIs(t, err, primary)
					require.ErrorIs(t, err, unix.EBADF)
					require.True(t, strings.HasPrefix(err.Error(), primary.Error()), "%v", err)
					require.ErrorContains(t, err, "reply")
				} else {
					require.Same(t, primary, err)
				}
				require.Equal(t, 1, tr.sent)
				requireClosedDescriptor(t, fd)
			},
		)
	}
}

// TestHIDLImportKeepsUsableTokenAndBorrowedDescriptor checks the successful typed consumer handoff.
//
// Example: the mapper token can be freed even if disposal of an unrelated FD failed.
func TestHIDLImportKeepsUsableTokenAndBorrowedDescriptor(t *testing.T) {
	t.Parallel()
	ctx, logOutput := cleanupLogContext(t)
	borrowed, _ := readPipeDescriptor(t)
	unread, _ := readPipeDescriptor(t)

	const (
		// mapperHandle is the service handle supplied by the HIDL lookup fixture.
		//
		// Example: import and free must address the service, not the service manager.
		mapperHandle = uint32(17)
		// importedToken is the opaque result of importing the test buffer.
		//
		// Example: free the exact token returned by a successful import.
		importedToken = uint64(0x123456789abcdef0)
	)
	tr := &lifecycleTransport{}
	// Script one HIDL service lookup, one import and one matching free.
	//
	// Example: do not retry the import because reply reclamation encountered EBADF.
	tr.reply = func(handle uint32, code binder.TransactionCode, flags binder.TransactionFlags, request *parcel.Parcel) (*parcel.Parcel, error) {
		require.Equal(t, binder.FlagAcceptFDs, flags)
		wire := parcel.New()
		wire.WriteInt32(0)
		switch tr.sent {
		case 1:
			require.Zero(t, handle)
			require.Equal(t, binder.FirstCallTransaction, code)
			wire.WriteStrongBinderLegacy(mapperHandle)
		case 2:
			require.Equal(t, mapperHandle, handle)
			require.Equal(t, binder.FirstCallTransaction+1, code)
			wire.WriteInt32(0)
			wire.WriteUint64(importedToken)
			wire.WriteFileDescriptor(unread)
			wire.WriteFileDescriptor(closedDescriptor)
		case 3:
			require.Equal(t, mapperHandle, handle)
			require.Equal(t, binder.FirstCallTransaction+2, code)
			payload := parcel.FromBytes(request.Data())
			payload.SetPosition(payload.Len() - 8)
			token, err := payload.ReadUint64()
			require.NoError(t, err)
			require.Equal(t, importedToken, token)
		default:
			t.Fatalf("unexpected HIDL call %d", tr.sent)
		}
		return receivedReply(wire), nil
	}
	mapper, err := hidlmapper.New(ctx, tr)
	require.NoError(t, err)
	token, err := mapper.ImportBuffer(ctx, []int32{borrowed}, []int32{42})
	require.NoError(t, err)
	require.Equal(t, importedToken, token)
	requireClosedDescriptor(t, unread)
	var stat unix.Stat_t
	require.NoError(t, unix.Fstat(int(borrowed), &stat))
	require.NoError(t, mapper.FreeBuffer(ctx, token))
	require.Equal(t, 3, tr.sent)
	requireCleanupDiagnostic(t, logOutput, "ImportBuffer")
}
