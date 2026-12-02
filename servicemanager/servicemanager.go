package servicemanager

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndroidGoLab/binder/binder"
	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/logger"
	"github.com/AndroidGoLab/binder/parcel"
)

const (
	serviceManagerHandle     = uint32(0)
	serviceManagerDescriptor = "android.os.IServiceManager"

	// legacyGetServiceTransaction is Android 10's native lookup transaction.
	//
	// Example: retrieve a service without resolving an AIDL method.
	legacyGetServiceTransaction = binder.FirstCallTransaction

	// legacyCheckServiceTransaction is Android 10's native nonblocking lookup.
	//
	// Example: check whether SurfaceFlinger is registered.
	legacyCheckServiceTransaction = binder.FirstCallTransaction + 1

	// legacyListServicesTransaction is Android 10's indexed enumeration transaction.
	//
	// Example: request one registered service by its zero-based index.
	legacyListServicesTransaction = binder.FirstCallTransaction + 3

	// legacyListEndStatus is the native service manager's enumeration terminator.
	//
	// Example: stop after the probe following the last registered service.
	legacyListEndStatus = int32(-1)

	// legacyMissingReplySize is the size of Android 10's absent-service word.
	//
	// Example: identify a null native service manager reply.
	legacyMissingReplySize = 4

	// dumpFlagPriorityAll combines all priority flags per IServiceManager.aidl:
	// DUMP_FLAG_PRIORITY_CRITICAL (1) | DUMP_FLAG_PRIORITY_HIGH (2)
	// | DUMP_FLAG_PRIORITY_NORMAL (4) | DUMP_FLAG_PRIORITY_DEFAULT (8).
	dumpFlagPriorityAll = int32(1 | 2 | 4 | 8)

	// maxServiceCount is the maximum number of services we accept from
	// ListServices replies. Guards against corrupted or malicious parcels
	// causing excessive allocations.
	maxServiceCount = int32(10000)
)

// ServiceManager provides access to Android's ServiceManager via Binder IPC.
type ServiceManager struct {
	remote   binder.IBinder
	identity binder.CallerIdentity
}

// New creates a ServiceManager client using the given transport.
func New(
	transport binder.VersionAwareTransport,
	opts ...Option,
) *ServiceManager {
	cfg := Options(opts).config()
	return &ServiceManager{
		remote:   binder.NewProxyBinder(transport, cfg.Identity, serviceManagerHandle),
		identity: cfg.Identity,
	}
}

// GetService retrieves a service by name with one transaction. It returns an
// error if the service is absent from the reply; it does not retry registration.
//
// Example: look up the package service.
func (sm *ServiceManager) GetService(
	ctx context.Context,
	name ServiceName,
) (_binder binder.IBinder, _err error) {
	logger.Tracef(ctx, "GetService(%q)", name)
	defer func() { logger.Tracef(ctx, "/GetService(%q): %v", name, _err) }()

	remote, err := sm.lookupService(ctx, name, "getService", legacyGetServiceTransaction)
	if err != nil {
		return nil, fmt.Errorf("servicemanager: GetService(%q): %w", name, err)
	}
	if remote == nil {
		return nil, fmt.Errorf("servicemanager: GetService(%q): service not found", name)
	}
	return remote, nil
}

// lookupService performs one lookup using the service manager's wire protocol.
//
// Example: decode Android 10's raw Binder reply for GetService or CheckService.
func (sm *ServiceManager) lookupService(
	ctx context.Context,
	name ServiceName,
	method binder.MethodName,
	legacyCode binder.TransactionCode,
) (_ binder.IBinder, _err error) {
	transport, err := sm.transport()
	if err != nil {
		return nil, err
	}
	// Android 10's native service manager predates the AIDL interface and
	// uses fixed lookup transaction codes, with no status in its reply.
	legacy := transport.APILevel() == binder.APILevelAndroid10
	code := legacyCode
	if !legacy {
		code, err = sm.resolveFixedRequest(ctx, method, "Ljava/lang/String;")
		if err != nil {
			return nil, err
		}
	}

	canonical := parcel.New()
	defer
	// Finish the original lookup request after any adapted request.
	//
	// Example: preserve a successfully decoded service handle.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, string(method), "request", canonical.Recycle())
	}()
	canonical.WriteInterfaceToken(serviceManagerDescriptor)
	data := canonical
	if legacy {
		data = canonical.Android10Request()
		if data != canonical {
			defer
			// Release the distinct Android 10 request before its original.
			//
			// Example: dispose of the handwritten lookup envelope.
			func() {
				binder.ReportParcelRecycleError(ctx, &_err, string(method), "adapted request", data.Recycle())
			}()
		}
	}
	data.WriteString16(string(name))

	reply, err := sm.remote.Transact(ctx, code, 0, data)
	if reply != nil && reply != data && reply != canonical {
		defer
		// Release the owned lookup reply after decoding or transport failure.
		//
		// Example: discard unread descriptors when the transport rejects a lookup.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, string(method), "reply", reply.Recycle())
		}()
	}
	if err != nil {
		return nil, err
	}
	if reply == nil || reply == data || reply == canonical {
		return nil, fmt.Errorf("%s: missing or aliased reply", method)
	}

	// The Android 10 service manager returns a single zero word when absent.
	if legacy && reply.Len() == legacyMissingReplySize {
		value, readErr := reply.ReadInt32()
		if readErr == nil && value == 0 {
			return nil, nil
		}
		return nil, errors.Join(errors.New("invalid legacy reply"), readErr)
	}

	if !legacy {
		if err := binder.ReadStatus(reply); err != nil {
			return nil, err
		}
	}

	reply.SetTargetAPILevel(transport.APILevel())
	service, err := binder.ReadBinderFromParcel(reply, transport, sm.identity)
	if err != nil {
		return nil, fmt.Errorf("reading binder: %w", err)
	}
	return service, nil
}

// CheckService checks if a service is registered without blocking.
// Returns nil, nil if the service is not found.
//
// Example: inspect whether SurfaceFlinger is available without retrying.
func (sm *ServiceManager) CheckService(
	ctx context.Context,
	name ServiceName,
) (_binder binder.IBinder, _err error) {
	logger.Tracef(ctx, "CheckService(%q)", name)
	defer func() { logger.Tracef(ctx, "/CheckService(%q): %v", name, _err) }()

	remote, err := sm.lookupService(ctx, name, "checkService", legacyCheckServiceTransaction)
	if err != nil {
		return nil, fmt.Errorf("servicemanager: CheckService(%q): %w", name, err)
	}
	return remote, nil
}

// ListServices returns the names of all registered services. Android 10 uses
// the same native status for enumeration completion and denied listing, so a
// denied list is indistinguishable from an empty list on that protocol.
//
// Example: discover the services available to the caller.
func (sm *ServiceManager) ListServices(
	ctx context.Context,
) (_services []ServiceName, _err error) {
	logger.Tracef(ctx, "ListServices")
	defer
	// Trace the outcome and count of the service listing.
	//
	// Example: correlate an empty service list with a successful reply.
	func() { logger.Tracef(ctx, "/ListServices: %d services, err=%v", len(_services), _err) }()

	transport, err := sm.transport()
	if err != nil {
		return nil, fmt.Errorf("servicemanager: ListServices: %w", err)
	}
	if transport.APILevel() == binder.APILevelAndroid10 {
		return sm.listServicesAndroid10(ctx)
	}

	code, err := sm.resolveFixedRequest(ctx, "listServices", "I")
	if err != nil {
		return nil, fmt.Errorf("servicemanager: ListServices: %w", err)
	}

	data := parcel.New()
	defer
	// Release the list request after its reply.
	//
	// Example: retain the decoded list despite a cleanup-only failure.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "ListServices", "request", data.Recycle())
	}()
	data.WriteInterfaceToken(serviceManagerDescriptor)
	data.WriteInt32(dumpFlagPriorityAll)

	reply, err := sm.remote.Transact(ctx, code, 0, data)
	if reply != nil && reply != data {
		defer
		// Release the owned list reply even on transport failure.
		//
		// Example: close unread reply descriptors without parsing a failed transaction.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "ListServices", "reply", reply.Recycle())
		}()
	}
	if err != nil {
		return nil, fmt.Errorf("servicemanager: ListServices: %w", err)
	}
	if reply == nil || reply == data {
		return nil, fmt.Errorf("servicemanager: ListServices: missing or aliased reply")
	}

	if err := binder.ReadStatus(reply); err != nil {
		return nil, fmt.Errorf("servicemanager: ListServices: %w", err)
	}

	count, err := reply.ReadInt32()
	if err != nil {
		return nil, fmt.Errorf("servicemanager: ListServices: reading count: %w", err)
	}

	if count < 0 {
		return nil, fmt.Errorf("servicemanager: ListServices: invalid service count: %d", count)
	}

	if count > maxServiceCount {
		return nil, fmt.Errorf("servicemanager: ListServices: service count %d exceeds maximum (%d)", count, maxServiceCount)
	}

	services := make([]ServiceName, 0, count)
	for i := int32(0); i < count; i++ {
		name, err := reply.ReadString16()
		if err != nil {
			return nil, fmt.Errorf("servicemanager: ListServices: reading service %d: %w", i, err)
		}
		services = append(services, ServiceName(name))
	}

	return services, nil
}

// listServicesAndroid10 enumerates the native service manager one name at a time.
// Android 10's handwritten protocol cannot be resolved from generated AIDL stubs.
//
// Example: list services on API 29 without a framework transaction-code table.
func (sm *ServiceManager) listServicesAndroid10(
	ctx context.Context,
) ([]ServiceName, error) {
	services := make([]ServiceName, 0)
	for index := int32(0); ; index++ {
		name, present, err := sm.listServiceAndroid10(ctx, index)
		if err != nil {
			return nil, fmt.Errorf("servicemanager: ListServices: service %d: %w", index, err)
		}
		if !present {
			return services, nil
		}
		// Probe the terminal index before rejecting another successful entry.
		if index == maxServiceCount {
			return nil, fmt.Errorf("servicemanager: ListServices: service count exceeds maximum (%d)", maxServiceCount)
		}
		services = append(services, name)
	}
}

// listServiceAndroid10 requests one native service name, or reports the end.
//
// Example: decode a raw String16 reply without an AIDL status or vector header.
func (sm *ServiceManager) listServiceAndroid10(
	ctx context.Context,
	index int32,
) (_ ServiceName, _ bool, _err error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	canonical := parcel.New()
	defer
	// Release the canonical request after its derived request and reply.
	//
	// Example: keep the native list termination and the checked cleanup separate.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "ListServices Android 10", "request", canonical.Recycle())
	}()
	canonical.WriteInterfaceToken(serviceManagerDescriptor)
	data := canonical.Android10Request()
	if data != canonical {
		defer
		// Dispose of the legacy request for this index.
		//
		// Example: release all request parcels before probing the next index.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "ListServices Android 10", "adapted request", data.Recycle())
		}()
	}
	data.WriteInt32(index)
	data.WriteInt32(dumpFlagPriorityAll)
	reply, err := sm.remote.Transact(ctx, legacyListServicesTransaction, 0, data)
	if reply != nil && reply != data && reply != canonical {
		defer
		// Dispose of this index's reply even on the native end status.
		//
		// Example: log cleanup failure without turning list completion into failure.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "ListServices Android 10", "reply", reply.Recycle())
		}()
	}
	if err != nil {
		var status *aidlerrors.TransactionStatusError
		if errors.As(err, &status) && status.Code == legacyListEndStatus {
			return "", false, nil
		}
		return "", false, err
	}
	if reply == nil || reply == data || reply == canonical {
		return "", false, fmt.Errorf("missing or aliased reply")
	}
	name, err := reply.ReadString16()
	if err != nil {
		return "", false, fmt.Errorf("reading service %d: %w", index, err)
	}
	return ServiceName(name), true, nil
}

// IsDeclared checks whether a service is declared in the VINTF manifest.
//
// Example: check a declared service before attempting to connect to it.
func (sm *ServiceManager) IsDeclared(
	ctx context.Context,
	name ServiceName,
) (_declared bool, _err error) {
	logger.Tracef(ctx, "IsDeclared(%q)", name)
	defer
	// Trace the declaration result separately from lookup failure.
	//
	// Example: distinguish an undeclared name from a failed request.
	func() { logger.Tracef(ctx, "/IsDeclared(%q): %v, err=%v", name, _declared, _err) }()

	code, err := sm.resolveFixedRequest(ctx, "isDeclared", "Ljava/lang/String;")
	if err != nil {
		return false, fmt.Errorf("servicemanager: IsDeclared(%q): %w", name, err)
	}

	data := parcel.New()
	defer
	// Release the request after its reply.
	//
	// Example: retain a valid declaration result despite cleanup failure.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "IsDeclared", "request", data.Recycle())
	}()
	data.WriteInterfaceToken(serviceManagerDescriptor)
	data.WriteString16(string(name))

	reply, err := sm.remote.Transact(ctx, code, 0, data)
	if reply != nil && reply != data {
		defer
		// Release any owned declaration reply.
		//
		// Example: discard a distinct reply accompanying a transport error.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "IsDeclared", "reply", reply.Recycle())
		}()
	}
	if err != nil {
		return false, fmt.Errorf("servicemanager: IsDeclared(%q): %w", name, err)
	}
	if reply == nil || reply == data {
		return false, fmt.Errorf("servicemanager: IsDeclared: missing or aliased reply")
	}

	if err := binder.ReadStatus(reply); err != nil {
		return false, fmt.Errorf("servicemanager: IsDeclared(%q): %w", name, err)
	}

	val, err := reply.ReadBool()
	if err != nil {
		return false, fmt.Errorf("servicemanager: IsDeclared(%q): reading result: %w", name, err)
	}

	return val, nil
}

// ErrPublicationUnknown means an AddService request may have been accepted;
// no valid success or rejection reply was available.
//
// Example: keep the stub registered while checking whether publication succeeded.
var ErrPublicationUnknown = errors.New("servicemanager: service publication outcome unknown")

// AddService publishes a Go service under the given name so that other
// processes can discover it via GetService/CheckService.
// The caller retains the service's lifetime. In particular, if the error matches
// ErrPublicationUnknown, the service may already be visible to other processes.
// The caller decides when to release the registration.
//
// Example: publish a caller-owned StubBinder and release it before closing its transport.
func (sm *ServiceManager) AddService(
	ctx context.Context,
	name ServiceName,
	service binder.IBinder,
	allowIsolated bool,
	dumpPriority int32,
) (_err error) {
	logger.Tracef(ctx, "AddService(%q)", name)
	defer
	// Trace the publication result, including an unknown outcome.
	//
	// Example: correlate an ambiguous reply with the attempted service name.
	func() { logger.Tracef(ctx, "/AddService(%q): %v", name, _err) }()

	transport, err := sm.transport()
	if err != nil {
		return fmt.Errorf("servicemanager: AddService(%q): %w", name, err)
	}

	code, err := sm.resolveFixedRequest(ctx, "addService", "Ljava/lang/String;", "Landroid/os/IBinder;", "Z", "I")
	if err != nil {
		return fmt.Errorf("servicemanager: AddService(%q): %w", name, err)
	}

	data := parcel.New()
	capabilities := binder.ProtocolCapabilitiesFromBinder(sm.remote)
	data.SetTargetAPILevel(capabilities.APILevel)
	data.SetDisplayInfoWireProfile(capabilities.DisplayInfoWireProfile)
	defer
	// Release the request and its registration leases.
	//
	// Example: do not report a committed service publication as failed.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "AddService", "request", data.Recycle())
	}()
	data.WriteInterfaceToken(serviceManagerDescriptor)
	data.WriteString16(string(name))
	if err := binder.WriteBinderToParcel(ctx, data, service, transport); err != nil {
		return fmt.Errorf("servicemanager: AddService(%q): write Binder: %w", name, err)
	}

	var allowIsolatedInt int32
	if allowIsolated {
		allowIsolatedInt = 1
	}
	data.WriteInt32(allowIsolatedInt)
	data.WriteInt32(dumpPriority)

	reply, err := sm.remote.Transact(ctx, code, 0, data)
	if reply != nil && reply != data {
		defer
		// Release any owned publication reply.
		//
		// Example: close unread descriptors even if the transaction failed.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "AddService", "reply", reply.Recycle())
		}()
	}
	if err != nil {
		return fmt.Errorf("servicemanager: AddService(%q): %w: %w", name, ErrPublicationUnknown, err)
	}
	if reply == nil || reply == data {
		return fmt.Errorf("servicemanager: AddService(%q): %w: missing or aliased reply", name, ErrPublicationUnknown)
	}

	if err := binder.ReadStatus(reply); err != nil {
		if !isApplicationRefusal(err) {
			return fmt.Errorf("servicemanager: AddService(%q): %w: %w", name, ErrPublicationUnknown, err)
		}
		return fmt.Errorf("servicemanager: AddService(%q): %w", name, err)
	}

	return nil
}

// resolveFixedRequest validates the fixed ServiceManager layout before marshaling.
//
// Example: refuse to register a stub when addService lacks its Binder parameter.
func (sm *ServiceManager) resolveFixedRequest(
	ctx context.Context,
	method binder.MethodName,
	signature ...string,
) (binder.TransactionCode, error) {
	metadata, err := sm.remote.ResolveMethod(ctx, serviceManagerDescriptor, method)
	if err != nil {
		return 0, err
	}
	if _, err := binder.PlanMethodParameters(signature, metadata.Signature, true); err != nil {
		return 0, fmt.Errorf("servicemanager: %s: %w", method, err)
	}
	return metadata.Code, nil
}

// isApplicationRefusal distinguishes an explicit publication rejection from an
// unknown outcome indicated by a decode error or non-application exception.
//
// Example: a Security exception confirms refusal; TransactionFailed does not.
func isApplicationRefusal(err error) bool {
	var status *aidlerrors.StatusError
	if !errors.As(err, &status) {
		return false
	}
	switch status.Exception {
	case aidlerrors.ExceptionSecurity, aidlerrors.ExceptionBadParcelable,
		aidlerrors.ExceptionIllegalArgument, aidlerrors.ExceptionNullPointer,
		aidlerrors.ExceptionIllegalState, aidlerrors.ExceptionNetworkMain,
		aidlerrors.ExceptionUnsupportedOperation, aidlerrors.ExceptionServiceSpecific,
		aidlerrors.ExceptionParcelable:
		return true
	default:
		return false
	}
}

// ErrNotProxyBinder is returned when the ServiceManager's remote IBinder
// is not a *binder.ProxyBinder, which prevents extracting the transport.
var ErrNotProxyBinder = errors.New("servicemanager: remote is not a *binder.ProxyBinder")

// transport extracts the VersionAwareTransport from the ProxyBinder.
func (sm *ServiceManager) transport() (binder.VersionAwareTransport, error) {
	pb, ok := sm.remote.(*binder.ProxyBinder)
	if !ok {
		return nil, ErrNotProxyBinder
	}
	return pb.Transport(), nil
}
