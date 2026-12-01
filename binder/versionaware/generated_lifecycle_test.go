//go:build linux

package versionaware_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AndroidGoLab/binder/android/app/blob"
	"github.com/AndroidGoLab/binder/android/media/midi"
	"github.com/AndroidGoLab/binder/binder"
	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/logger"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/facebookincubator/go-belt/tool/logger/implementation/stdlib"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	// lifecycleHandle is the client-visible endpoint in proxy fixtures.
	//
	// Example: distinguish a service handle from a local receiver cookie.
	lifecycleHandle = uint32(7)

	// lifecycleCode is the transaction selected by the fixture resolver.
	//
	// Example: assert the emitted call sends the resolved code.
	lifecycleCode = binder.FirstCallTransaction + 41

	// closedDescriptor is outside the Linux descriptor table; closing it returns EBADF.
	//
	// Example: force a real close failure without letting another test reuse the number.
	closedDescriptor = int32(math.MaxInt32)

	// firstWitnessDescriptor leaves low descriptor slots to ordinary process I/O.
	//
	// Example: reserve an isolated slot for a deterministic descriptor reuse check.
	firstWitnessDescriptor = 200
)

// descriptorMinOffset assigns disjoint minimum descriptor slots to parallel cases.
//
// Example: two concurrently discarded replies cannot reuse each other's witness FDs.
var descriptorMinOffset atomic.Int32

// lifecycleTransport exposes the wire transaction and local registration boundaries.
//
// Example: run an emitted proxy against a scripted reply without a device.
type lifecycleTransport struct {
	binder.VersionAwareTransport
	apiLevel     int
	resolveErr   error
	resolved     int
	sent         int
	registered   []uintptr
	unregistered []uintptr
	reply        func(uint32, binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error)
}

// APILevel supplies the service-manager protocol revision.
//
// Example: select the Android 10 native list protocol in a host fixture.
func (tr *lifecycleTransport) APILevel() int { return tr.apiLevel }

// ResolveMethodSignature returns no version-specific parameter override.
//
// Example: exercise the emitted method's declared two-argument signature.
func (*lifecycleTransport) ResolveMethodSignature(
	_ context.Context,
	_ string,
	_ string,
) []string {
	return nil
}

// ResolveCode returns the selected code or raises the injected resolution failure.
//
// Example: stop after the request has already acquired its serialization lease.
func (tr *lifecycleTransport) ResolveCode(
	_ context.Context,
	_ string,
	_ string,
) (binder.TransactionCode, error) {
	tr.resolved++
	return lifecycleCode, tr.resolveErr
}

// ResolveMethod returns fixture metadata before any request resources are acquired.
//
// Example: a failed lookup must not pin callback registrations.
func (tr *lifecycleTransport) ResolveMethod(context.Context, binder.Descriptor, binder.MethodName) (binder.MethodMetadata, error) {
	tr.resolved++
	return binder.MethodMetadata{Code: lifecycleCode}, tr.resolveErr
}

// ProtocolCapabilities selects the AIDL binder reference layout with stability words.
//
// Example: serialize two local Binder callbacks for a modern endpoint.
func (tr *lifecycleTransport) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilities{APILevel: tr.apiLevel}
}

// RegisterReceiver assigns a cookie for a stub's local namespace.
//
// Example: confirm the first argument's callback was registered before the second failed.
func (tr *lifecycleTransport) RegisterReceiver(
	_ context.Context,
	_ binder.TransactionReceiver,
) uintptr {
	cookie := uintptr(len(tr.registered) + 1)
	tr.registered = append(tr.registered, cookie)
	return cookie
}

// UnregisterReceiver records the release of a local callback registration.
//
// Example: check a request's cleanup made it possible to unregister exactly once.
func (tr *lifecycleTransport) UnregisterReceiver(
	_ context.Context,
	cookie uintptr,
) error {
	tr.unregistered = append(tr.unregistered, cookie)
	return nil
}

// Transact records the send and hands the still-borrowed request to the fixture.
//
// Example: inspect callback pins and wire bytes before returning from send.
func (tr *lifecycleTransport) Transact(
	_ context.Context,
	handle uint32,
	code binder.TransactionCode,
	flags binder.TransactionFlags,
	request *parcel.Parcel,
) (*parcel.Parcel, error) {
	tr.sent++
	return tr.reply(handle, code, flags, request)
}

// readPipeDescriptor creates a readable FD in an isolated slot and its write peer.
//
// Example: encode the FD into a received parcel and keep its peer for a round trip.
func readPipeDescriptor(t *testing.T) (int32, *os.File) {
	t.Helper()
	read, write, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(
		// Close the pipe's original endpoints, which the parcel never owns.
		//
		// Example: release the retained peer after the transferred FD is tested.
		func() {
			require.NoError(t, read.Close())
			require.NoError(t, write.Close())
		},
	)
	fd, err := unix.FcntlInt(read.Fd(), unix.F_DUPFD_CLOEXEC, firstWitnessDescriptor+int(descriptorMinOffset.Add(1)))
	require.NoError(t, err)
	t.Cleanup(
		// Release the test slot if the method transferred or failed to close it.
		//
		// Example: a red witness does not leak the descriptor left by the old proxy.
		func() {
			if err := unix.Close(fd); !errors.Is(err, unix.EBADF) {
				require.NoError(t, err)
			}
		},
	)
	return int32(fd), write
}

// requireClosedDescriptor checks that the receiver relinquished the descriptor slot.
//
// Example: an unread reply sibling must close even when another descriptor transfers.
func requireClosedDescriptor(
	t *testing.T,
	fd int32,
) {
	t.Helper()
	var stat unix.Stat_t
	require.ErrorIs(t, unix.Fstat(int(fd), &stat), unix.EBADF)
}

// receivedReply gives the recipient ownership of the descriptor objects in wire.
//
// Example: represent the reply that would normally come from the Binder driver.
func receivedReply(wire *parcel.Parcel) *parcel.Parcel {
	return parcel.FromReceivedBytes(wire.Data(), wire.Objects())
}

// replyRelease observes the reply's cursor at its cleanup boundary.
//
// Example: prove that a transport-error reply was discarded without a status read.
type replyRelease struct {
	parcel   *parcel.Parcel
	position int
	calls    int
	reclaim  func()
}

// Release records cursor consumption and optionally opens a replacement descriptor.
//
// Example: check that duplicate cleanup cannot close a newly reused descriptor slot.
func (r *replyRelease) Release() {
	r.position = r.parcel.Position()
	r.calls++
	if r.reclaim != nil {
		r.reclaim()
	}
}

// cleanupLogContext records contextual diagnostics in an independent logger.
//
// Example: verify a committed one-way send reports failed reply disposal without an error return.
func cleanupLogContext(t *testing.T) (context.Context, *bytes.Buffer) {
	var dst bytes.Buffer
	l := stdlib.New(log.New(&dst, "", 0), logger.LevelDebug)
	return logger.CtxWithLogger(t.Context(), l), &dst
}

// requireCleanupDiagnostic verifies one diagnostic describes the operation, role and OS cause.
//
// Example: an unusable extra FD does not invalidate a successfully returned primary FD.
func requireCleanupDiagnostic(
	t *testing.T,
	output *bytes.Buffer,
	operations ...string,
) {
	t.Helper()
	var matches int
	for line := range strings.Lines(strings.ToLower(output.String())) {
		if !strings.Contains(line, unix.EBADF.Error()) {
			continue
		}
		matchedOperation := false
		for _, operation := range operations {
			matchedOperation = matchedOperation || strings.Contains(line, strings.ToLower(operation))
		}
		require.True(t, matchedOperation, "%q does not identify any of %q", line, operations)
		require.Contains(t, line, "reply")
		matches++
	}
	require.Equal(t, 1, matches, "cleanup diagnostics: %s", output.String())
}

// TestEmittedProxyReleasesRequestLeaseBeforeSendFailure exercises both pre-send exits.
//
// Example: the second local binder is in another namespace after the first was pinned.
func TestEmittedProxyReleasesRequestLeaseBeforeSendFailure(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"later marshal", "resolve"} {
		t.Run(failure,
			// Marshal two local stubs and fail before any request is sent.
			//
			// Example: resolution failure also recycles a request containing two leases.
			func(t *testing.T) {
				tr := &lifecycleTransport{apiLevel: 34}
				first, second := binder.NewStubBinder(&midi.MidiManagerStub{}), binder.NewStubBinder(&midi.MidiManagerStub{})
				secondOwner := tr
				resolveErr := errors.New("fixture code resolution failed")
				if failure == "later marshal" {
					secondOwner = &lifecycleTransport{}
					require.NotZero(t, second.RegisterWithTransport(t.Context(), secondOwner))
				} else {
					tr.resolveErr = resolveErr
				}
				proxy := midi.NewMidiManagerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle))
				err := proxy.CloseDevice(t.Context(), first, second)
				if failure == "later marshal" {
					require.ErrorContains(t, err, "another transport")
					require.Equal(t, 1, tr.resolved)
					require.Len(t, tr.registered, 1)
				} else {
					require.ErrorIs(t, err, resolveErr)
					require.Equal(t, 1, tr.resolved)
					require.Empty(t, tr.registered)
				}
				require.Zero(t, tr.sent)
				releaseCtx, cancel := context.WithCancel(t.Context())
				cancel()
				require.NoError(t, first.Release(releaseCtx))
				require.NoError(t, second.Release(releaseCtx))
				require.Equal(t, tr.registered, tr.unregistered)
				require.NoError(t, first.Release(releaseCtx))
				require.Equal(t, tr.registered, tr.unregistered)
				if secondOwner != tr {
					require.Equal(t, secondOwner.registered, secondOwner.unregistered)
				}
			},
		)
	}
}

// TestEmittedProxyBorrowsPinnedRequestDuringSend verifies the send sees both live callbacks.
//
// Example: releasing the first callback during the transaction must wait for the proxy's lease.
func TestEmittedProxyBorrowsPinnedRequestDuringSend(t *testing.T) {
	t.Parallel()
	tr := &lifecycleTransport{apiLevel: 34}
	first, second := binder.NewStubBinder(&midi.MidiManagerStub{}), binder.NewStubBinder(&midi.MidiManagerStub{})
	releaseCtx, cancel := context.WithCancel(t.Context())
	cancel()
	var sent *parcel.Parcel
	// Examine the canonical request before returning a successful sync status.
	//
	// Example: a borrower must see original bytes, offsets and generated transaction flags.
	tr.reply = func(handle uint32, code binder.TransactionCode, flags binder.TransactionFlags, request *parcel.Parcel) (*parcel.Parcel, error) {
		require.Equal(t, lifecycleHandle, handle)
		require.Equal(t, lifecycleCode, code)
		require.Equal(t, binder.FlagAcceptFDs, flags)
		require.Zero(t, request.Position())
		wire := parcel.FromBytesWithObjects(request.Data(), request.Objects())
		require.Len(t, wire.Objects(), 2)
		descriptor, err := wire.ReadInterfaceToken()
		require.NoError(t, err)
		require.Equal(t, midi.DescriptorIMidiManager, descriptor)
		for i, stub := range []*binder.StubBinder{first, second} {
			require.Equal(t, uint64(wire.Position()), wire.Objects()[i])
			ref, err := wire.ReadBinderReference()
			require.NoError(t, err)
			require.Equal(t, parcel.BinderReferenceLocal, ref.Kind)
			require.EqualValues(t, stub.Cookie(), ref.Cookie)
		}
		require.Equal(t, wire.Len(), wire.Position())
		require.ErrorIs(t, first.Release(releaseCtx), context.Canceled)
		require.ErrorIs(t, second.Release(releaseCtx), context.Canceled)
		require.Empty(t, tr.unregistered)
		sent = request
		reply := parcel.New()
		binder.WriteStatus(reply, nil)
		return reply, nil
	}
	proxy := midi.NewMidiManagerProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle))
	require.NoError(t, proxy.CloseDevice(t.Context(), first, second))
	require.Equal(t, 1, tr.sent)
	require.Empty(t, sent.Data())
	require.Empty(t, sent.Objects())
	require.NoError(t, first.Release(releaseCtx))
	require.NoError(t, second.Release(releaseCtx))
	require.Len(t, tr.registered, 2)
	require.Equal(t, tr.registered, tr.unregistered)
}

// TestEmittedProxyDiscardsTransportErrorReply preserves the primary and avoids output decode.
//
// Example: a valid PFD inside a reply returned with an error must close unread.
func TestEmittedProxyDiscardsTransportErrorReply(t *testing.T) {
	t.Parallel()
	for _, withCleanupFailure := range []bool{false, true} {
		name := "primary only"
		if withCleanupFailure {
			name = "primary and close failure"
		}
		t.Run(name,
			// Return a transport failure together with an otherwise decodable reply.
			//
			// Example: attaching an invalid descriptor exposes both typed causes in order.
			func(t *testing.T) {
				fd, _ := readPipeDescriptor(t)
				wire := parcel.New()
				binder.WriteStatus(wire, nil)
				wire.WriteParcelFileDescriptor(fd)
				if withCleanupFailure {
					wire.WriteFileDescriptor(closedDescriptor)
				}
				reply := receivedReply(wire)
				observer := &replyRelease{parcel: reply}
				requestObserver := &replyRelease{
					// Ensure a distinct reply is disposed before releasing the request.
					//
					// Example: a primary with cleanup failures retains recipient-before-sender order.
					reclaim: func() { require.Equal(t, 1, observer.calls) },
				}
				reply.RetainBinderLease(observer)
				primary := &aidlerrors.TransactionError{Code: aidlerrors.TransactionErrorDeadObject}
				tr := &lifecycleTransport{
					// Supply both a reply and the failed-transaction outcome.
					//
					// Example: returning the reply does not mean the method succeeded.
					reply: func(
						_ uint32,
						_ binder.TransactionCode,
						_ binder.TransactionFlags,
						p *parcel.Parcel,
					) (*parcel.Parcel, error) {
						requestObserver.parcel = p
						p.RetainBinderLease(requestObserver)
						return reply, primary
					},
				}
				proxy := blob.NewBlobStoreSessionProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle))
				_, err := proxy.OpenRead(t.Context())
				if withCleanupFailure {
					require.ErrorIs(t, err, primary)
					var actual *aidlerrors.TransactionError
					require.ErrorAs(t, err, &actual)
					require.Same(t, primary, actual)
					require.ErrorIs(t, err, unix.EBADF)
					require.True(t, strings.HasPrefix(err.Error(), primary.Error()), "%v", err)
					require.ErrorContains(t, err, "reply")
				} else {
					require.Same(t, primary, err)
				}
				require.Equal(t, 1, tr.sent)
				require.Equal(t, 1, observer.calls)
				require.Equal(t, 1, requestObserver.calls)
				require.Zero(t, observer.position)
				requireClosedDescriptor(t, fd)
			},
		)
	}
}

// TestEmittedProxyRejectsInvalidSyncReply verifies contextual failure for a missing or aliased reply.
//
// Example: a request must not be read as the reply or suppress a real transport error.
func TestEmittedProxyRejectsInvalidSyncReply(t *testing.T) {
	t.Parallel()
	primary := &aidlerrors.TransactionError{Code: aidlerrors.TransactionErrorDeadObject}
	for _, tc := range []struct {
		name    string
		alias   bool
		primary error
	}{
		{name: "nil reply"},
		{name: "request alias", alias: true},
		{name: "request alias on failure", alias: true, primary: primary},
	} {
		t.Run(tc.name,
			// Record the original request at its release boundary.
			//
			// Example: an alias must never cause a status read from the request.
			func(t *testing.T) {
				observer := &replyRelease{}
				tr := &lifecycleTransport{
					// Return either the request itself or no reply.
					//
					// Example: a broken custom transport violates the sync reply contract.
					reply: func(_ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
						observer.parcel = p
						p.RetainBinderLease(observer)
						if tc.alias {
							return p, tc.primary
						}
						return nil, tc.primary
					},
				}
				proxy := blob.NewBlobStoreSessionProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle))
				var err error
				require.NotPanics(t,
					// Convert a nil reply dereference into a focused assertion failure.
					//
					// Example: the baseline panic does not prevent other red cases from running.
					func() { _, err = proxy.OpenRead(t.Context()) },
				)
				if tc.primary != nil {
					require.Same(t, primary, err)
				} else {
					require.ErrorContains(t, err, "reply")
					require.Contains(t, strings.ToLower(err.Error()), "openread")
				}
				require.Equal(t, 1, observer.calls)
				require.Zero(t, observer.position)
				require.Equal(t, 1, tr.sent)
			},
		)
	}
}

// TestEmittedProxyRetainsDecodePrimary disposes of unread FDs on status or truncated output errors.
//
// Example: an incomplete PFD must fail even though Binder reports success.
func TestEmittedProxyRetainsDecodePrimary(t *testing.T) {
	t.Parallel()
	for _, statusFailure := range []bool{true, false} {
		name := "truncated output"
		if statusFailure {
			name = "remote status"
		}
		t.Run(name,
			// Place an owned FD outside the valid part consumed by the decoder.
			//
			// Example: start after a descriptor object, then hit the end of a truncated PFD.
			func(t *testing.T) {
				fd, _ := readPipeDescriptor(t)
				wire := parcel.New()
				wire.WriteFileDescriptor(fd)
				wire.WriteFileDescriptor(closedDescriptor)
				start := wire.Len()
				wantStatus := &aidlerrors.StatusError{Exception: aidlerrors.ExceptionServiceSpecific, ServiceSpecificCode: 17}
				if statusFailure {
					binder.WriteStatus(wire, wantStatus)
				} else {
					binder.WriteStatus(wire, nil)
					wire.WriteInt32(1) // Non-null PFD, missing the following hasComm word.
				}
				reply := receivedReply(wire)
				reply.SetPosition(start)
				tr := &lifecycleTransport{
					// Return a reply with a failing status or a truncated body, not a transport error.
					//
					// Example: distinguish a remote application error from a failed send.
					reply: func(uint32, binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error) {
						return reply, nil
					},
				}
				proxy := blob.NewBlobStoreSessionProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle))
				_, err := proxy.OpenRead(t.Context())
				require.ErrorIs(t, err, unix.EBADF)
				if statusFailure {
					var status *aidlerrors.StatusError
					require.ErrorAs(t, err, &status)
					require.Equal(t, wantStatus.Exception, status.Exception)
					require.Equal(t, wantStatus.ServiceSpecificCode, status.ServiceSpecificCode)
				} else {
					require.ErrorContains(t, err, "ParcelFileDescriptor hasComm")
					require.ErrorContains(t, err, "read beyond end")
				}
				requireClosedDescriptor(t, fd)
				require.Equal(t, 1, tr.sent)
			},
		)
	}
}

// TestEmittedProxyPreservesTransferredDescriptorOnCleanupFailure keeps a committed result usable.
//
// Example: the caller can read the returned pipe even though disposing an extra FD failed.
func TestEmittedProxyPreservesTransferredDescriptorOnCleanupFailure(t *testing.T) {
	t.Parallel()
	ctx, logOutput := cleanupLogContext(t)
	fd, peer := readPipeDescriptor(t)
	unread, _ := readPipeDescriptor(t)
	wire := parcel.New()
	binder.WriteStatus(wire, nil)
	wire.WriteParcelFileDescriptor(fd)
	wire.WriteFileDescriptor(unread)
	wire.WriteFileDescriptor(closedDescriptor)
	reply := receivedReply(wire)
	source, _ := readPipeDescriptor(t)
	observer := &replyRelease{parcel: reply}
	// Reopen the unread descriptor slot during reply release, after kernel-close.
	//
	// Example: a repeated cleanup must not close the replacement descriptor.
	observer.reclaim = func() {
		requireClosedDescriptor(t, unread)
		newFD, err := unix.FcntlInt(uintptr(source), unix.F_DUPFD_CLOEXEC, int(unread))
		require.NoError(t, err)
		if newFD != int(unread) {
			require.NoError(t, unix.Close(newFD))
			t.Fatalf("replacement FD slot %d was not reused (got %d)", unread, newFD)
		}
	}
	reply.RetainBinderLease(observer)
	tr := &lifecycleTransport{
		// Return one useful result and two extra descriptor objects.
		//
		// Example: a successful result is not turned into a resource-plus-error response.
		reply: func(uint32, binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error) {
			return reply, nil
		},
	}
	proxy := blob.NewBlobStoreSessionProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle))
	got, err := proxy.OpenRead(ctx)
	require.NoError(t, err)
	require.Equal(t, fd, got)
	require.Equal(t, 1, tr.sent)
	require.Equal(t, 1, observer.calls)
	var replacement unix.Stat_t
	require.NoError(t, unix.Fstat(int(unread), &replacement))
	var expected unix.Stat_t
	require.NoError(t, unix.Fstat(int(source), &expected))
	require.Equal(t, expected.Ino, replacement.Ino)
	marker := []byte{0x25}
	written, err := peer.Write(marker)
	require.NoError(t, err)
	require.Equal(t, 1, written)
	var data [1]byte
	n, err := unix.Read(int(got), data[:])
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, marker, data[:])
	requireCleanupDiagnostic(t, logOutput, "OpenRead")
}

// TestEmittedOnewayDisposesReplyWithoutDecodingKeepsCommittedSend checks one-way ownership.
//
// Example: a nonempty reply to a one-way send is discarded rather than read as status.
func TestEmittedOnewayDisposesReplyWithoutDecodingKeepsCommittedSend(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"nil", "distinct", "alias"} {
		t.Run(mode,
			// Allow nil or defensive discard without changing the single send's outcome.
			//
			// Example: a distinct reply with malformed status still releases its descriptor.
			func(t *testing.T) {
				ctx, logOutput := cleanupLogContext(t)
				var fd int32
				var reply *parcel.Parcel
				observer := &replyRelease{}
				if mode == "distinct" {
					fd, _ = readPipeDescriptor(t)
					wire := parcel.New()
					binder.WriteStatus(wire, &aidlerrors.StatusError{Exception: aidlerrors.ExceptionSecurity, Message: "not for a one-way caller"})
					wire.WriteFileDescriptor(fd)
					wire.WriteFileDescriptor(closedDescriptor)
					reply = receivedReply(wire)
					observer.parcel = reply
					reply.RetainBinderLease(observer)
				}
				tr := &lifecycleTransport{
					// Check the wire send was one-way and supply the selected reply shape.
					//
					// Example: an unexpected alias remains the proxy's own request.
					reply: func(_ uint32, _ binder.TransactionCode, flags binder.TransactionFlags, request *parcel.Parcel) (*parcel.Parcel, error) {
						require.Equal(t, binder.FlagOneway|binder.FlagAcceptFDs, flags)
						if mode == "alias" {
							observer.parcel = request
							request.RetainBinderLease(observer)
							return request, nil
						}
						return reply, nil
					},
				}
				proxy := blob.NewBlobCommitCallbackProxy(binder.NewProxyBinder(tr, binder.CallerIdentity{}, lifecycleHandle))
				require.NoError(t, proxy.OnResult(ctx, 42))
				require.Equal(t, 1, tr.sent)
				if mode != "nil" {
					require.Equal(t, 1, observer.calls)
					require.Zero(t, observer.position)
				}
				if mode == "distinct" {
					requireClosedDescriptor(t, fd)
					requireCleanupDiagnostic(t, logOutput, "OnResult")
				}
			},
		)
	}
}
