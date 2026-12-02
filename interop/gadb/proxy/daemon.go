//go:build linux

package proxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/facebookincubator/go-belt/tool/logger"
	"github.com/xaionaro-go/observability"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// Daemon is a device-side TCP server that forwards binder transactions
// from a host-side proxy to the Android binder driver and, on the same
// listener, runs host-requested programs, an interactive shell and
// service shell commands (`_CMD`), all as the daemon's own user
// (RunCommand / CommandRequest; disconnect semantics are in command.go's
// command-session protocol doc).
//
// Example: d, err := NewDaemon(ctx, DaemonOptionListenAddr(":7100")); d.Serve(ctx).
type Daemon struct {
	listenAddr string
	driver     *kernelbinder.Driver
	transport  *versionaware.Transport
	sm         *servicemanager.ServiceManager

	// descriptorCache maps AIDL interface descriptors to their IBinder handles.
	descriptorCache   map[string]binder.IBinder
	descriptorCacheMu sync.RWMutex
}

// NewDaemon opens the binder driver and creates a ServiceManager.
func NewDaemon(
	ctx context.Context,
	opts ...DaemonOption,
) (_ *Daemon, _err error) {
	logger.Tracef(ctx, "NewDaemon")
	defer func() { logger.Tracef(ctx, "/NewDaemon: %v", _err) }()

	cfg := DaemonOptions(opts).config()

	driver, err := kernelbinder.Open(ctx, binder.WithMapSize(cfg.MapSize))
	if err != nil {
		return nil, fmt.Errorf("opening binder driver: %w", err)
	}
	defer func() {
		if _err != nil {
			_ = driver.Close(ctx)
		}
	}()

	transport, err := versionaware.NewTransport(ctx, driver, 0, versionaware.OptionAndroidMethodSources())
	if err != nil {
		return nil, fmt.Errorf("creating version-aware transport: %w", err)
	}

	sm := servicemanager.New(transport)

	return &Daemon{
		listenAddr:      cfg.ListenAddr,
		driver:          driver,
		transport:       transport,
		sm:              sm,
		descriptorCache: make(map[string]binder.IBinder),
	}, nil
}

// Serve accepts TCP connections on the listen address and serves each:
// binder transactions forwarded from host-side proxies, and command
// sessions (programs, shells, service shell commands; see RunCommand).
// It blocks until ctx is cancelled.
//
// Example: go d.Serve(ctx) after NewDaemon(ctx, DaemonOptionListenAddr(":7100")).
func (d *Daemon) Serve(
	ctx context.Context,
) (_err error) {
	logger.Tracef(ctx, "Serve")
	defer
	// Trace the result.
	//
	// Example: "/Serve: context canceled".
	func() { logger.Tracef(ctx, "/Serve: %v", _err) }()

	ln, err := net.Listen("tcp", d.listenAddr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", d.listenAddr, err)
	}
	defer
	// Close the listener; ctx ending may have closed it already.
	//
	// Example: after Accept failed.
	func() {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			_err = errors.Join(_err, fmt.Errorf("closing listener: %w", err))
		}
	}()

	logger.Debugf(ctx, "daemon listening on %s", ln.Addr())

	stop := context.AfterFunc(ctx,
		// Close the listener when ctx ends so Accept unblocks.
		//
		// Example: SIGTERM cancels binder-proxyd's ctx.
		func() {
			if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				logger.Debugf(ctx, "closing listener: %v", err)
			}
		})
	defer stop()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
				return fmt.Errorf("accepting connection: %w", err)
			}
		}

		logger.Debugf(ctx, "accepted connection from %s", conn.RemoteAddr())
		observability.Go(ctx,
			// Serve the connection until its client is done.
			//
			// Example: one host's binder transactions, or one command session.
			func(ctx context.Context) { d.serveConnection(ctx, conn) })
	}
}

// Close releases the binder driver.
func (d *Daemon) Close(
	ctx context.Context,
) error {
	return d.driver.Close(ctx)
}

// serveConnection processes requests on a single TCP connection: an
// optional capability negotiation, then transactions and wire feature
// queries, or one command session that takes the connection over. It is
// the connection's only closer.
//
// Example: Serve runs it per accepted connection.
func (d *Daemon) serveConnection(
	ctx context.Context,
	conn net.Conn,
) {
	defer
	// Close the connection once its requests are done.
	//
	// TODO: closing while a command session's host stdin is still unread
	// makes the kernel reset the connection, which can drop queued output
	// and the exit frame. The drain belongs to the session's host reader:
	// half-close the write side after the final frame, let the host
	// reader run to EOF, then close.
	//
	// Example: after the client hung up, or a command session ended.
	func() {
		if err := conn.Close(); err != nil {
			logger.Debugf(ctx, "closing connection: %v", err)
		}
	}()
	first := true
	negotiated := false

	for ctx.Err() == nil {
		var length uint32
		if err := binary.Read(conn, binary.BigEndian, &length); err != nil {
			logger.Debugf(ctx, "reading request length: %v", err)
			return
		}
		var err error
		switch length {
		case capabilitiesMarker:
			err = d.answerCapabilities(conn, first)
			negotiated = err == nil
		case commandRequestMarker:
			// A command session owns the rest of the connection.
			d.serveCommand(ctx, conn)
			return
		case wireFeatureQueryMarker:
			err = d.answerWireFeatureQuery(conn, !negotiated)
		case methodQueryMarker:
			err = d.answerMethodQuery(ctx, conn, !negotiated)
		case serviceQueryMarker:
			err = d.answerServiceQuery(ctx, conn, negotiated)
		default:
			err = d.answerTransaction(ctx, conn, length)
		}
		if err != nil {
			logger.Debugf(ctx, "ending connection: %v", err)
			return
		}
		first = false
	}
}

// answerCapabilities answers a capability request, which must be the
// connection's first; an error ends the connection.
//
// Example: the host's NewRemoteTransport handshake.
func (d *Daemon) answerCapabilities(
	conn net.Conn,
	first bool,
) error {
	if !first {
		return fmt.Errorf("capability request must be first")
	}
	if err := readCapabilitiesRequest(conn); err != nil {
		return fmt.Errorf("reading capability request: %w", err)
	}
	if err := writeCapabilitiesResponse(conn, d.transport.ProtocolCapabilities()); err != nil {
		return fmt.Errorf("writing capability response: %w", err)
	}
	return nil
}

// answerWireFeatureQuery answers one wire feature query, which must follow
// capability negotiation; an error ends the connection.
//
// Example: the host asks for an aconfig flag's state.
func (d *Daemon) answerWireFeatureQuery(
	conn net.Conn,
	first bool,
) error {
	if first {
		return fmt.Errorf("wire feature query before capability negotiation")
	}
	name, err := readWireFeatureQuery(conn)
	if err != nil {
		return fmt.Errorf("reading wire feature query: %w", err)
	}
	if err := writeWireFeatureAnswer(conn, d.transport.ProtocolCapabilities().WireFeatures, name); err != nil {
		return fmt.Errorf("writing wire feature answer: %w", err)
	}
	return nil
}

// answerMethodQuery resolves method metadata without issuing a Binder transaction.
//
// Example: look up a method on the daemon rather than the host's bundled tables.
func (d *Daemon) answerMethodQuery(
	ctx context.Context,
	conn net.Conn,
	first bool,
) error {
	if first {
		return fmt.Errorf("method query before capability negotiation")
	}
	name, err := readMethodQuery(conn)
	if err != nil {
		return fmt.Errorf("reading method query: %w", err)
	}
	metadata, err := d.transport.ResolveMethod(ctx, name.Descriptor, name.Method)
	var answer methodAnswer
	switch {
	case err == nil:
		answer.Metadata = metadata
	case errors.Is(err, binder.ErrUnknownDescriptor):
		answer.Resolution = methodUnknownDescriptor
	case errors.Is(err, binder.ErrUnknownMethod):
		answer.Resolution = methodUnknown
	default:
		answer.Resolution = methodRejected
		answer.Detail = err.Error()
	}
	return writeMethodAnswer(conn, answer)
}

// answerTransaction reads one transaction request of the given length,
// executes it and writes the response; an error ends the connection.
//
// Example: a host-side proxy's IThermalService call.
func (d *Daemon) answerTransaction(
	ctx context.Context,
	conn net.Conn,
	length uint32,
) error {
	descriptor, code, flags, data, err := readRequestBody(conn, length)
	if err != nil {
		return fmt.Errorf("reading request: %w", err)
	}
	logger.Debugf(ctx, "request: descriptor=%s code=%d flags=%d data_len=%d", descriptor, code, flags, len(data))

	replyData, statusCode := d.executeTransaction(ctx, descriptor, code, flags, data)
	if err := WriteResponse(conn, statusCode, replyData); err != nil {
		return fmt.Errorf("writing response: %w", err)
	}
	return nil
}

// statusTransactFailed is the status code returned when the transaction
// cannot be executed (service not found, transact error, etc.).
const statusTransactFailed = 1

// executeTransaction resolves the service for the descriptor and
// executes the binder transaction.
//
// Example: forward an object-free request and return its reply bytes.
func (d *Daemon) executeTransaction(
	ctx context.Context,
	descriptor string,
	code uint32,
	flags uint32,
	data []byte,
) (replyData []byte, statusCode uint32) {
	svc, err := d.resolveService(ctx, descriptor)
	if err != nil {
		logger.Warnf(ctx, "resolving service for %q: %v", descriptor, err)
		return nil, statusTransactFailed
	}

	p := parcel.FromBytes(data)
	defer
	// Recycle the request after forwarding the transaction.
	//
	// Example: report cleanup failure without changing the daemon's successful status.
	func() {
		binder.ReportParcelRecycleError(ctx, nil, "Daemon.executeTransaction", "request", p.Recycle())
	}()
	reply, err := svc.Transact(
		ctx,
		binder.TransactionCode(code),
		binder.TransactionFlags(flags),
		p,
	)
	if reply != nil && reply != p {
		defer
		// Recycle the received reply after retaining the returned payload.
		//
		// Example: the byte slice remains valid after the parcel is reset.
		func() {
			binder.ReportParcelRecycleError(ctx, nil, "Daemon.executeTransaction", "reply", reply.Recycle())
		}()
	}
	if err != nil {
		logger.Warnf(ctx, "transact %s code=%d: %v", descriptor, code, err)
		return nil, statusTransactFailed
	}
	if reply == nil || reply == p {
		if binder.TransactionFlags(flags)&binder.FlagOneway != 0 {
			return nil, 0
		}
		logger.Warnf(ctx, "transact %s code=%d: missing or aliased reply", descriptor, code)
		return nil, statusTransactFailed
	}
	if reply.HasTransferMetadata() {
		logger.Warnf(ctx, "transact %s code=%d: remote transaction cannot transfer Binder objects or file descriptors", descriptor, code)
		return nil, statusTransactFailed
	}

	return reply.Data(), 0
}

// resolveService finds the IBinder for a given AIDL interface descriptor.
// Uses a cache to avoid repeated lookups.
func (d *Daemon) resolveService(
	ctx context.Context,
	descriptor string,
) (binder.IBinder, error) {
	// Fast path: cached.
	d.descriptorCacheMu.RLock()
	svc, ok := d.descriptorCache[descriptor]
	d.descriptorCacheMu.RUnlock()
	if ok {
		return svc, nil
	}

	// Slow path: scan all services to find the one with this descriptor.
	d.descriptorCacheMu.Lock()
	defer d.descriptorCacheMu.Unlock()

	// Double-check after acquiring write lock.
	if svc, ok := d.descriptorCache[descriptor]; ok {
		return svc, nil
	}

	// Special case: the ServiceManager descriptor is always handle 0.
	if descriptor == "android.os.IServiceManager" {
		smBinder := binder.NewProxyBinder(d.transport, binder.DefaultCallerIdentity(), 0)
		d.descriptorCache[descriptor] = smBinder
		return smBinder, nil
	}

	services, err := d.sm.ListServices(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing services: %w", err)
	}

	for _, name := range services {
		// Skip services we have already resolved.
		svcBinder, err := d.sm.GetService(ctx, name)
		if err != nil {
			logger.Debugf(ctx, "getting service %q: %v", name, err)
			continue
		}

		svcDescriptor, err := queryDescriptor(ctx, svcBinder)
		if err != nil {
			logger.Debugf(ctx, "querying descriptor for %q: %v", name, err)
			continue
		}

		d.descriptorCache[svcDescriptor] = svcBinder

		if svcDescriptor == descriptor {
			return svcBinder, nil
		}
	}

	return nil, fmt.Errorf("no service found for descriptor %q", descriptor)
}

// queryDescriptor sends INTERFACE_TRANSACTION to an IBinder to learn
// its AIDL interface descriptor string.
func queryDescriptor(
	ctx context.Context,
	svc binder.IBinder,
) (_ string, _err error) {
	data := parcel.New()
	defer
	// Recycle the request after the descriptor lookup.
	//
	// Example: preserve a successfully queried descriptor.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "queryDescriptor", "request", data.Recycle())
	}()

	reply, err := svc.Transact(ctx, binder.InterfaceTransaction, 0, data)
	if reply != nil && reply != data {
		defer
		// Recycle the owned descriptor reply.
		//
		// Example: close unread descriptors without decoding a failed reply.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "queryDescriptor", "reply", reply.Recycle())
		}()
	}
	if err != nil {
		return "", fmt.Errorf("INTERFACE_TRANSACTION: %w", err)
	}
	if reply == nil || reply == data {
		return "", fmt.Errorf("INTERFACE_TRANSACTION: missing or aliased reply")
	}

	desc, err := reply.ReadString16()
	if err != nil {
		return "", fmt.Errorf("reading descriptor: %w", err)
	}

	return desc, nil
}
