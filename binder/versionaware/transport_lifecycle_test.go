//go:build linux

package versionaware

import (
	"context"
	"errors"
	"math"
	"os"
	"testing"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
)

// lifecycleInnerTransport exposes the raw call boundary for adapter and revision tests.
//
// Example: return the borrowed request itself from a malformed transport implementation.
type lifecycleInnerTransport struct {
	binder.Transport
	transact func(uint32, binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error)
	released []uint32
}

// Transact passes the raw wire request to the scenario.
//
// Example: check that the Android 10 adapter shifted an FD offset without taking its ownership.
func (tr *lifecycleInnerTransport) Transact(
	_ context.Context,
	handle uint32,
	code binder.TransactionCode,
	flags binder.TransactionFlags,
	request *parcel.Parcel,
) (*parcel.Parcel, error) {
	return tr.transact(handle, code, flags, request)
}

// ReleaseHandle records release of a revision probe's acquired service handle.
//
// Example: expect one release after checking all candidate responses.
func (tr *lifecycleInnerTransport) ReleaseHandle(
	_ context.Context,
	handle uint32,
) error {
	tr.released = append(tr.released, handle)
	return nil
}

// TestAdapterOwnsPrivateCloneButBorrowsOriginal observes both sides of the API-29 boundary.
//
// Example: a borrowed descriptor and lease remain valid after the translated envelope is cleaned.
func TestAdapterOwnsPrivateCloneButBorrowsOriginal(t *testing.T) {
	t.Parallel()
	primary := errors.New("fixture rejected transaction")
	for _, tc := range []struct {
		name    string
		api     int
		primary error
	}{
		{name: "translated API 29", api: binder.APILevelAndroid10},
		{name: "translated API 29 with transport failure", api: binder.APILevelAndroid10, primary: primary},
		{name: "modern pass-through", api: 34},
	} {
		t.Run(tc.name,
			// Preserve the caller's request and clean only a distinct adapted request.
			//
			// Example: the adapter must not consume bytes, object offsets, position, leases or FDs.
			func(t *testing.T) {
				read, write, err := os.Pipe()
				require.NoError(t, err)
				t.Cleanup(
					// Close both pipe endpoints, neither of which belongs to this transaction.
					//
					// Example: borrowed descriptors are closed by their original owner.
					func() {
						require.NoError(t, read.Close())
						require.NoError(t, write.Close())
					},
				)
				original := parcel.New()
				original.WriteInterfaceToken("fixture.ILifecycle")
				original.WriteFileDescriptor(int32(read.Fd()))
				original.SetPosition(4)
				lease := &translationLease{}
				original.RetainBinderLease(lease)
				data, offsets := original.Data(), original.Objects()
				inputBytes := append([]byte(nil), data...)
				inputOffsets := append([]uint64(nil), offsets...)
				var borrowedRequest *parcel.Parcel
				wireReply := parcel.New()
				wireReply.WriteInt32(42)
				inner := &lifecycleInnerTransport{
					// Inspect the borrow before returning a distinct consumer-owned reply.
					//
					// Example: a clone's header is four bytes shorter and its FD offset shifts.
					transact: func(_ uint32, _ binder.TransactionCode, _ binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
						borrowedRequest = p
						require.Zero(t, lease.releases)
						if tc.api == binder.APILevelAndroid10 {
							require.NotSame(t, original, p)
							require.Zero(t, p.Position())
							require.Equal(t, inputBytes[:8], p.Data()[:8])
							require.Equal(t, inputBytes[12:], p.Data()[8:])
							require.Equal(t, []uint64{inputOffsets[0] - 4}, p.Objects())
						} else {
							require.Same(t, original, p)
							require.Equal(t, 4, p.Position())
						}
						return wireReply, tc.primary
					},
				}
				tr := &Transport{inner: inner, apiLevel: tc.api}
				reply, err := tr.Transact(t.Context(), 1, binder.FirstCallTransaction, 0, original)
				if tc.primary == nil {
					require.NoError(t, err)
				} else {
					require.Same(t, primary, err)
				}
				require.Same(t, wireReply, reply)
				require.Equal(t, tc.api, reply.TargetAPILevel())
				value, err := reply.ReadInt32()
				require.NoError(t, err)
				require.Equal(t, int32(42), value)
				require.NoError(t, reply.Recycle())
				if tc.api == binder.APILevelAndroid10 {
					require.Empty(t, borrowedRequest.Data())
					require.Empty(t, borrowedRequest.Objects())
				}
				require.Equal(t, inputBytes, original.Data())
				require.Equal(t, inputOffsets, original.Objects())
				require.Equal(t, 4, original.Position())
				require.Zero(t, original.TargetAPILevel())
				require.Zero(t, lease.releases)
				_, err = read.Stat()
				require.NoError(t, err)
				require.NoError(t, original.Recycle())
				require.Equal(t, 1, lease.releases)
				_, err = read.Stat()
				require.NoError(t, err)
			},
		)
	}
}

// TestAdapterNeverForwardsRequestAliases verifies that aliases are not decorated or returned as replies.
//
// Example: ignoring a one-way alias keeps the committed send successful but returning a sync alias does not.
func TestAdapterNeverForwardsRequestAliases(t *testing.T) {
	t.Parallel()
	primary := errors.New("fixture binder transport failed")
	for _, tc := range []struct {
		name     string
		api      int
		original bool
		flags    binder.TransactionFlags
		primary  error
	}{
		{name: "modern original", api: 34, original: true},
		{name: "API 29 original", api: binder.APILevelAndroid10, original: true},
		{name: "API 29 clone", api: binder.APILevelAndroid10},
		{name: "API 29 clone on failed send", api: binder.APILevelAndroid10, primary: primary},
		{name: "API 29 clone on one-way success", api: binder.APILevelAndroid10, flags: binder.FlagOneway},
	} {
		t.Run(tc.name,
			// Produce an alias of either the inner request or the canonical request.
			//
			// Example: even a transport retaining the original cannot return it as an owned reply.
			func(t *testing.T) {
				original := parcel.New()
				original.WriteInterfaceToken("fixture.ILifecycle")
				lease := &translationLease{}
				original.RetainBinderLease(lease)
				var innerRequest *parcel.Parcel
				inner := &lifecycleInnerTransport{
					// Return the alias selected by the scenario.
					//
					// Example: an existing transport error remains the primary instead of an alias error.
					transact: func(_ uint32, _ binder.TransactionCode, flags binder.TransactionFlags, p *parcel.Parcel) (*parcel.Parcel, error) {
						require.Equal(t, tc.flags, flags)
						innerRequest = p
						if tc.original {
							return original, tc.primary
						}
						return p, tc.primary
					},
				}
				tr := &Transport{inner: inner, apiLevel: tc.api}
				reply, err := tr.Transact(t.Context(), 1, binder.FirstCallTransaction, tc.flags, original)
				require.Nil(t, reply)
				switch {
				case tc.primary != nil:
					require.Same(t, primary, err)
				case tc.flags == binder.FlagOneway:
					require.NoError(t, err)
				default:
					require.ErrorContains(t, err, "reply")
				}
				require.Zero(t, original.TargetAPILevel())
				require.NotEmpty(t, original.Data())
				require.Zero(t, lease.releases)
				if tc.api == binder.APILevelAndroid10 {
					require.NotSame(t, original, innerRequest)
					require.Empty(t, innerRequest.Data())
				}
				require.NoError(t, original.Recycle())
				require.Equal(t, 1, lease.releases)
			},
		)
	}
}

// TestRevisionProbesDisposeFailedRepliesBeforeUsingNextCandidate checks lookup and probe cleanup.
//
// Example: an error with the matching size does not win; a later valid reply wins despite FD close failure.
func TestRevisionProbesDisposeFailedRepliesBeforeUsingNextCandidate(t *testing.T) {
	// This test supplies an isolated pair of revisions through package-wide tables.
	const (
		// probeAPI is the fixture target level.
		//
		// Example: supply two distinct revision candidates without referencing generated snapshots.
		probeAPI = 34
		// activityHandle identifies the looked-up service.
		//
		// Example: probes must use this handle instead of the service-manager handle.
		activityHandle = uint32(17)
		// firstLookup is rejected by the fixture service manager.
		//
		// Example: check that the discarded reply is released before trying the next code.
		firstLookup = binder.FirstCallTransaction + 10
		// secondLookup returns the valid activity handle.
		//
		// Example: allow probing to proceed after disposal of the first reply.
		secondLookup = binder.FirstCallTransaction + 11
		// firstProbe returns the right wire size but a failed transaction outcome.
		//
		// Example: a reply accompanying an error does not identify a revision.
		firstProbe = binder.FirstCallTransaction + 12
		// secondProbe supplies the successful length-matching probe.
		//
		// Example: cleanup-only failure must not turn it into an unmatched revision.
		secondProbe = binder.FirstCallTransaction + 13
	)
	oldRevisions, oldTables := Revisions, Tables
	Revisions = APIRevisions{probeAPI: {"34.bad", "34.valid"}}
	// CompiledTable.Resolve binary-searches, so entries must be sorted by
	// descriptor ("android.app.IActivityManager" < "android.os.IServiceManager"),
	// as generated tables are; out of order, checkService resolves to 0.
	Tables = MultiVersionTable{
		"34.bad": {
			{Descriptor: activityManagerDescriptor, Methods: []MethodEntry{{Method: "isUserAMonkey", Code: firstProbe}}},
			{Descriptor: serviceManagerDescriptor, Methods: []MethodEntry{{Method: "checkService", Code: firstLookup}}},
		},
		"34.valid": {
			{Descriptor: activityManagerDescriptor, Methods: []MethodEntry{{Method: "isUserAMonkey", Code: secondProbe}}},
			{Descriptor: serviceManagerDescriptor, Methods: []MethodEntry{{Method: "checkService", Code: secondLookup}}},
		},
	}
	t.Cleanup(
		// Restore the process-wide version snapshots after the isolated scenario.
		//
		// Example: other tests still see the original revision tables.
		func() { Revisions, Tables = oldRevisions, oldTables },
	)
	for rev, table := range Tables {
		require.True(t, table.IsSorted(), "fixture table %s must be sorted for Resolve", rev)
	}
	var codes []binder.TransactionCode
	var requestLeases []*translationLease
	failedLookupReply := &translationLease{}
	failedProbeReply := &translationLease{}
	acceptedProbeReply := &translationLease{}
	inner := &lifecycleInnerTransport{
		// Supply each lookup/probe outcome and check ownership before the next dispatch.
		//
		// Example: a failed candidate is disposed of immediately, not when probing completes.
		transact: func(handle uint32, code binder.TransactionCode, _ binder.TransactionFlags, request *parcel.Parcel) (*parcel.Parcel, error) {
			codes = append(codes, code)
			if len(requestLeases) != 0 {
				require.Equal(t, 1, requestLeases[len(requestLeases)-1].releases)
			}
			pin := &translationLease{}
			request.RetainBinderLease(pin)
			requestLeases = append(requestLeases, pin)
			reply := parcel.New()
			binder.WriteStatus(reply, nil)
			switch code {
			case firstLookup:
				require.Zero(t, handle)
				reply.RetainBinderLease(failedLookupReply)
				return reply, errors.New("fixture rejected lookup code")
			case secondLookup:
				require.Zero(t, handle)
				require.Equal(t, 1, failedLookupReply.releases)
				reply.WriteStrongBinder(activityHandle)
				return reply, nil
			case firstProbe:
				require.Equal(t, activityHandle, handle)
				reply.WriteBool(true)
				reply.RetainBinderLease(failedProbeReply)
				return reply, errors.New("fixture rejected probe code")
			case secondProbe:
				require.Equal(t, activityHandle, handle)
				require.Equal(t, 1, failedProbeReply.releases)
				reply.WriteBool(false)
				payloadLen := reply.Len()
				reply.WriteFileDescriptor(math.MaxInt32)
				incoming := parcel.FromReceivedBytes(reply.Data(), reply.Objects())
				incoming.SetReadLimit(payloadLen)
				incoming.RetainBinderLease(acceptedProbeReply)
				return incoming, nil
			default:
				t.Fatalf("unexpected probe transaction %d", code)
				return nil, nil
			}
		},
	}
	revision, err := probeRevision(t.Context(), inner, probeAPI)
	require.NoError(t, err)
	require.Equal(t, Revision("34.valid"), revision)
	require.Equal(t, []binder.TransactionCode{firstLookup, secondLookup, firstProbe, secondProbe}, codes)
	require.Equal(t, []uint32{activityHandle}, inner.released)
	require.Equal(t, 1, acceptedProbeReply.releases)
	for _, lease := range requestLeases {
		require.Equal(t, 1, lease.releases)
	}
}
