// Register a Go binder service using a generated AIDL stub.
//
// Same functionality as server_service (ping + echo), but uses the
// generated IPingService proxy and stub from com/example/ipingservice.go
// instead of raw OnTransaction + WriteString16. The AIDL source is at
// tools/pkg/3rdparty/examples/aidl/com/example/IPingService.aidl.
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/server_service_aidl ./examples/server_service_aidl/
//	adb push build/server_service_aidl /data/local/tmp/ && adb shell /data/local/tmp/server_service_aidl
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/com/example"
	aidlerrors "github.com/AndroidGoLab/binder/errors"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/servicemanager"
)

const serviceName = "com.example.ping"

// pingImpl implements the generated IPingServiceServer interface.
type pingImpl struct{}

func (p *pingImpl) Ping(ctx context.Context) (string, error) {
	return "pong", nil
}

func (p *pingImpl) Echo(ctx context.Context, message string) (string, error) {
	return message, nil
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run owns the generated service's local registration until the example exits.
//
// Example: release the generated stub even if the remote test fails.
func run(ctx context.Context) (resultErr error) {
	driver, err := kernelbinder.Open(ctx, binder.WithMapSize(128*1024))
	if err != nil {
		return fmt.Errorf("open binder: %w", err)
	}
	defer // Close the driver after cleaning up its local registration.
	//
	// Example: preserve a driver shutdown failure with any RPC failure.
	func() { resultErr = errors.Join(resultErr, driver.Close(context.Background())) }()

	transport, err := versionaware.NewTransport(ctx, driver, 0)
	if err != nil {
		return fmt.Errorf("transport: %w", err)
	}

	sm := servicemanager.New(transport)

	// Create a typed stub from our implementation.
	stub := example.NewPingServiceStub(&pingImpl{})

	registration := stub.AsBinder().(*binder.StubBinder)
	defer // Release the same local stub the generated interface publishes.
	//
	// Example: unregister the typed stub after either test path.
	func() { resultErr = errors.Join(resultErr, registration.Release(context.Background())) }()
	err = sm.AddService(ctx, servicemanager.ServiceName(serviceName), registration, false, 0)

	switch err {
	case nil:
		fmt.Printf("Registered service %q\n", serviceName)
		return remoteTest(ctx, sm)
	default:
		if errors.Is(err, servicemanager.ErrPublicationUnknown) {
			return fmt.Errorf("cannot confirm service publication: %w", err)
		}
		var se *aidlerrors.StatusError
		if errors.As(err, &se) && se.Exception == aidlerrors.ExceptionSecurity {
			fmt.Println("AddService denied by SELinux (expected from shell).")
			fmt.Println("Falling back to in-process self-test.")
		} else {
			fmt.Fprintf(os.Stderr, "add service: %v\n", err)
			fmt.Fprintf(os.Stderr, "Falling back to in-process self-test.\n\n")
		}
		return inProcessTest(ctx, stub)
	}
}

// remoteTest looks up the service and calls it through binder IPC.
//
// Example: verify a published PingService responds to Ping and Echo.
func remoteTest(
	ctx context.Context,
	sm *servicemanager.ServiceManager,
) error {
	remote, err := sm.GetService(ctx, servicemanager.ServiceName(serviceName))
	if err != nil {
		return fmt.Errorf("get service: %w", err)
	}

	proxy := example.NewPingServiceProxy(remote)

	result, err := proxy.Ping(ctx)
	if err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	fmt.Printf("Ping -> %q\n", result)

	result, err = proxy.Echo(ctx, "hello from Go")
	if err != nil {
		return fmt.Errorf("echo: %w", err)
	}
	fmt.Printf("Echo -> %q\n", result)

	fmt.Println("All remote tests passed.")
	return nil
}

// inProcessTest calls the stub directly (no binder IPC).
//
// Example: verify the service logic directly when shell policy denies publication.
func inProcessTest(
	ctx context.Context,
	stub example.IPingService,
) error {
	result, err := stub.Ping(ctx)
	if err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	fmt.Printf("Ping -> %q\n", result)

	result, err = stub.Echo(ctx, "hello from Go")
	if err != nil {
		return fmt.Errorf("echo: %w", err)
	}
	fmt.Printf("Echo -> %q\n", result)

	fmt.Println("All in-process tests passed.")
	return nil
}
