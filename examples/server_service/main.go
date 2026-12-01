// Register a Go service with the ServiceManager and call it back.
//
// Demonstrates implementing binder.TransactionReceiver — the server-side
// binder interface — and registering it via AddService. When running in
// a restricted SELinux context (e.g. shell), AddService will be denied;
// in that case the example falls back to an in-process self-test that
// exercises the same OnTransaction code path.
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/server_service ./examples/server_service/
//	adb push build/server_service /data/local/tmp/ && adb shell /data/local/tmp/server_service
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
)

const (
	pingServiceDescriptor = "com.example.IPingService"
	pingServiceName       = "com.example.ping"

	codePing = binder.FirstCallTransaction + 0
	codeEcho = binder.FirstCallTransaction + 1
)

// pingService implements binder.TransactionReceiver for a simple
// ping/echo service.
type pingService struct{}

func (s *pingService) Descriptor() string {
	return pingServiceDescriptor
}

func (s *pingService) OnTransaction(
	ctx context.Context,
	code binder.TransactionCode,
	data *parcel.Parcel,
) (*parcel.Parcel, error) {
	if _, err := data.ReadInterfaceToken(); err != nil {
		return nil, err
	}

	switch code {
	case codePing:
		reply := parcel.New()
		binder.WriteStatus(reply, nil)
		reply.WriteString16("pong")
		return reply, nil

	case codeEcho:
		msg, err := data.ReadString16()
		if err != nil {
			reply := parcel.New()
			binder.WriteStatus(reply, fmt.Errorf("reading echo argument: %w", err))
			return reply, nil
		}

		reply := parcel.New()
		binder.WriteStatus(reply, nil)
		reply.WriteString16(msg)
		return reply, nil

	default:
		return nil, fmt.Errorf("unknown transaction code %d", code)
	}
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run keeps the registration alive until the service example finishes.
//
// Example: release a rejected registration before closing its Binder driver.
func run(ctx context.Context) (resultErr error) {
	driver, err := kernelbinder.Open(ctx, binder.WithMapSize(128*1024))
	if err != nil {
		return fmt.Errorf("open binder: %w", err)
	}
	defer // Close the driver after the registration has been released.
	//
	// Example: report driver shutdown errors along with a failed test.
	func() { resultErr = errors.Join(resultErr, driver.Close(context.Background())) }()

	transport, err := versionaware.NewTransport(ctx, driver, 0)
	if err != nil {
		return fmt.Errorf("version-aware transport: %w", err)
	}

	sm := servicemanager.New(transport)

	// Register our ping service with the service manager.
	svc := &pingService{}
	stub := binder.NewStubBinder(svc)
	defer // Release the caller-owned registration even after a rejected publication.
	//
	// Example: do not leave a receiver installed after the fallback.
	func() { resultErr = errors.Join(resultErr, stub.Release(context.Background())) }()
	err = sm.AddService(ctx, servicemanager.ServiceName(pingServiceName), stub, false, 0)

	switch err {
	case nil:
		fmt.Printf("Registered service %q\n", pingServiceName)
		err = remoteTest(ctx, sm)

	default:
		if errors.Is(err, servicemanager.ErrPublicationUnknown) {
			return fmt.Errorf("cannot confirm service publication: %w", err)
		}
		// AddService typically fails from the shell SELinux context.
		// Show the error and fall back to an in-process self-test.
		var se *aidlerrors.StatusError
		if errors.As(err, &se) && se.Exception == aidlerrors.ExceptionSecurity {
			fmt.Printf("AddService denied by SELinux (expected from shell context).\n")
			fmt.Printf("Falling back to in-process self-test.\n\n")
		} else {
			fmt.Fprintf(os.Stderr, "add service: %v\n", err)
			fmt.Fprintf(os.Stderr, "Falling back to in-process self-test.\n\n")
		}
		err = inProcessTest(ctx, svc)
	}
	return err
}

// remoteTest looks up the service via the ServiceManager and calls it
// through the binder driver, exercising the full IPC path.
//
// Example: exercise ping then echo before reporting a successful device round trip.
func remoteTest(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
) error {
	remote, err := sm.GetService(ctx, servicemanager.ServiceName(pingServiceName))
	if err != nil {
		return fmt.Errorf("get service: %w", err)
	}

	if err := callPing(ctx, remote); err != nil {
		return err
	}
	if err := callEcho(ctx, remote, "hello from Go"); err != nil {
		return err
	}
	fmt.Println("All remote self-tests passed.")
	return nil
}

// inProcessTest calls OnTransaction directly, verifying the handler
// logic without requiring ServiceManager registration.
//
// Example: run the ping and echo checks despite ServiceManager registration denial.
func inProcessTest(
	ctx context.Context,
	svc *pingService,
) (_err error) {
	// Ping
	{
		data := parcel.New()
		defer
		// Release the request without replacing the original transaction result.
		//
		// Example: retain a primary status error when disposal also fails.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "in-process ping", "request", data.Recycle())
		}()
		data.WriteInterfaceToken(pingServiceDescriptor)

		reply, err := svc.OnTransaction(ctx, codePing, data)
		switch {
		case reply != nil && reply != data:
			defer
			// Release the reply without replacing the original transaction result.
			//
			// Example: retain a primary status error when disposal also fails.
			func() {
				binder.ReportParcelRecycleError(ctx, &_err, "in-process ping", "reply", reply.Recycle())
			}()
		case err == nil:
			err = fmt.Errorf("expected a distinct Binder reply")
		}
		if err != nil {
			return fmt.Errorf("in-process ping: %w", err)
		}

		if err := binder.ReadStatus(reply); err != nil {
			return fmt.Errorf("in-process ping status: %w", err)
		}

		result, err := reply.ReadString16()
		if err != nil {
			return fmt.Errorf("in-process ping read: %w", err)
		}
		fmt.Printf("Ping -> %q\n", result)
	}

	// Echo
	{
		data := parcel.New()
		defer
		// Release the request without replacing the original transaction result.
		//
		// Example: retain a primary status error when disposal also fails.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "in-process echo", "request", data.Recycle())
		}()
		data.WriteInterfaceToken(pingServiceDescriptor)
		data.WriteString16("hello from Go")

		reply, err := svc.OnTransaction(ctx, codeEcho, data)
		switch {
		case reply != nil && reply != data:
			defer
			// Release the reply without replacing the original transaction result.
			//
			// Example: retain a primary status error when disposal also fails.
			func() {
				binder.ReportParcelRecycleError(ctx, &_err, "in-process echo", "reply", reply.Recycle())
			}()
		case err == nil:
			err = fmt.Errorf("expected a distinct Binder reply")
		}
		if err != nil {
			return fmt.Errorf("in-process echo: %w", err)
		}

		if err := binder.ReadStatus(reply); err != nil {
			return fmt.Errorf("in-process echo status: %w", err)
		}

		result, err := reply.ReadString16()
		if err != nil {
			return fmt.Errorf("in-process echo read: %w", err)
		}
		fmt.Printf("Echo -> %q\n", result)
	}

	fmt.Println("All in-process self-tests passed.")
	return nil
}

// callPing verifies the example service through Binder IPC.
//
// Example: print the decoded ping response after a successful status.
func callPing(
	ctx context.Context,
	remote binder.IBinder,
) (_err error) {
	data := parcel.New()
	defer
	// Release the request without replacing the original transaction result.
	//
	// Example: retain a primary status error when disposal also fails.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "ping", "request", data.Recycle())
	}()
	data.WriteInterfaceToken(pingServiceDescriptor)

	reply, err := remote.Transact(ctx, codePing, 0, data)
	switch {
	case reply != nil && reply != data:
		defer
		// Release the reply without replacing the original transaction result.
		//
		// Example: retain a primary status error when disposal also fails.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "ping", "reply", reply.Recycle())
		}()
	case err == nil:
		err = fmt.Errorf("expected a distinct Binder reply")
	}
	if err != nil {
		return fmt.Errorf("ping transact: %w", err)
	}

	if err := binder.ReadStatus(reply); err != nil {
		return fmt.Errorf("ping status: %w", err)
	}

	result, err := reply.ReadString16()
	if err != nil {
		return fmt.Errorf("ping read result: %w", err)
	}
	fmt.Printf("Ping -> %q\n", result)
	return nil
}

// callEcho sends and verifies an echo through Binder IPC.
//
// Example: print the service response to a caller-supplied message.
func callEcho(
	ctx context.Context,
	remote binder.IBinder,
	msg string,
) (_err error) {
	data := parcel.New()
	defer
	// Release the request without replacing the original transaction result.
	//
	// Example: retain a primary status error when disposal also fails.
	func() {
		binder.ReportParcelRecycleError(ctx, &_err, "echo", "request", data.Recycle())
	}()
	data.WriteInterfaceToken(pingServiceDescriptor)
	data.WriteString16(msg)

	reply, err := remote.Transact(ctx, codeEcho, 0, data)
	switch {
	case reply != nil && reply != data:
		defer
		// Release the reply without replacing the original transaction result.
		//
		// Example: retain a primary status error when disposal also fails.
		func() {
			binder.ReportParcelRecycleError(ctx, &_err, "echo", "reply", reply.Recycle())
		}()
	case err == nil:
		err = fmt.Errorf("expected a distinct Binder reply")
	}
	if err != nil {
		return fmt.Errorf("echo transact: %w", err)
	}

	if err := binder.ReadStatus(reply); err != nil {
		return fmt.Errorf("echo status: %w", err)
	}

	result, err := reply.ReadString16()
	if err != nil {
		return fmt.Errorf("echo read result: %w", err)
	}
	fmt.Printf("Echo -> %q\n", result)
	return nil
}
