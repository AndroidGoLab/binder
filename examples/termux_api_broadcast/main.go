// Call a Termux:API method over binder: broadcast the request Intent to
// com.termux.api/.TermuxApiReceiver and print the reply Termux:API writes
// to an abstract Unix socket, as the termux-api CLI does.
//
// TermuxApiReceiver is not exported, so the broadcast reaches it only from
// the com.termux uid; run this binary as that app (run-as com.termux).
//
// Build:
//
//	GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build -o build/termux_api_broadcast ./examples/termux_api_broadcast/
//	adb push build/termux_api_broadcast /data/local/tmp/
//	adb shell "run-as com.termux sh -c 'cp /data/local/tmp/termux_api_broadcast . && ./termux_api_broadcast -method BatteryStatus'"
//
// A String[] extra, e.g. MediaScanner paths:
//
//	./termux_api_broadcast -method MediaScanner -verbose -esa paths=/sdcard/a.txt,/sdcard/b.txt
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/AndroidGoLab/binder/android/app"
	"github.com/AndroidGoLab/binder/android/content"
	osTypes "github.com/AndroidGoLab/binder/android/os/types"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/kernelbinder"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/AndroidGoLab/binder/servicemanager"
)

const (
	// flagIncludeStoppedPackages is Intent.FLAG_INCLUDE_STOPPED_PACKAGES,
	// which the termux-api CLI sets so a stopped Termux:API still receives it.
	flagIncludeStoppedPackages = 0x20

	// replyTimeout bounds the wait for Termux:API to connect to the
	// output socket; the broadcast itself returns before the receiver runs.
	replyTimeout = 15 * time.Second
)

// stringArrayExtras collects repeatable "-esa key=v1,v2" flags.
//
// Example: -esa paths=/sdcard/a.txt,/sdcard/b.txt.
type stringArrayExtras []string

// String renders the collected flags.
//
// Example: flag package usage output.
func (e *stringArrayExtras) String() string { return strings.Join(*e, " ") }

// Set adds one "key=v1,v2" flag value.
//
// Example: flag.Var(&extras, "esa", ...).
func (e *stringArrayExtras) Set(v string) error {
	if !strings.Contains(v, "=") {
		return fmt.Errorf("want key=v1,v2, got %q", v)
	}
	*e = append(*e, v)
	return nil
}

// request is one Termux:API call.
//
// Example: {Method: "BatteryStatus"}.
type request struct {
	Method      string
	Stdin       string
	Verbose     bool
	StringLists stringArrayExtras
}

func main() {
	var req request
	flag.StringVar(&req.Method, "method", "BatteryStatus", "Termux:API api_method")
	flag.StringVar(&req.Stdin, "stdin", "", "data written to the input socket")
	flag.BoolVar(&req.Verbose, "verbose", false, "add the boolean extra verbose=true")
	flag.Var(&req.StringLists, "esa", "key=v1,v2 String[] extra (repeatable)")
	flag.Parse()

	if err := run(context.Background(), req); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run sends req to Termux:API and prints its reply.
//
// Example: run(ctx, request{Method: "BatteryStatus"}).
func run(
	ctx context.Context,
	req request,
) error {
	socketBase := fmt.Sprintf("binder-termux-api-%d", os.Getpid())
	in, err := net.Listen("unix", "@"+socketBase+"-in")
	if err != nil {
		return fmt.Errorf("listen on the input socket: %w", err)
	}
	defer in.Close()
	out, err := net.Listen("unix", "@"+socketBase+"-out")
	if err != nil {
		return fmt.Errorf("listen on the output socket: %w", err)
	}
	defer out.Close()

	driver, err := kernelbinder.Open(ctx, binder.WithMapSize(128*1024))
	if err != nil {
		return fmt.Errorf("open binder: %w", err)
	}
	defer driver.Close(ctx)
	transport, err := versionaware.NewTransport(ctx, driver, 0)
	if err != nil {
		return fmt.Errorf("version-aware transport: %w", err)
	}
	svc, err := servicemanager.New(transport).GetService(ctx, servicemanager.ActivityService)
	if err != nil {
		return fmt.Errorf("get activity service: %w", err)
	}

	intent := content.Intent{
		Flags:  flagIncludeStoppedPackages,
		Extras: requestExtras(req, socketBase),
	}
	intent.ComponentName.Package = "com.termux.api"
	intent.ComponentName.Class = "com.termux.api.TermuxApiReceiver"
	result, err := app.NewActivityManagerProxy(svc).BroadcastIntentWithFeature(
		ctx, nil, intent, "", nil, 0, "", osTypes.Bundle{}, nil, nil, nil, -1, osTypes.Bundle{}, false, false,
	)
	if err != nil {
		return fmt.Errorf("broadcast: %w", err)
	}
	fmt.Printf("broadcast result=%d\n", result)

	reply, err := exchange(ctx, in, out, req.Stdin)
	if err != nil {
		return err
	}
	fmt.Printf("%s", reply)
	return nil
}

// requestExtras builds the extras the termux-api CLI sends.
//
// Example: requestExtras(request{Method: "BatteryStatus"}, "x").
func requestExtras(
	req request,
	socketBase string,
) *osTypes.Bundle {
	extras := &osTypes.Bundle{}
	extras.Put("socket_input", parcel.StringValue(socketBase+"-in"))
	extras.Put("socket_output", parcel.StringValue(socketBase+"-out"))
	extras.Put("api_method", parcel.StringValue(req.Method))
	if req.Verbose {
		extras.Put("verbose", parcel.BoolValue(true))
	}
	for _, kv := range req.StringLists {
		key, values, _ := strings.Cut(kv, "=")
		var array parcel.StringArrayValue
		for _, v := range strings.Split(values, ",") {
			array = append(array, &v)
		}
		extras.Put(key, array)
	}
	return extras
}

// exchange writes stdin to the receiver's input connection and returns
// everything it writes to the output connection.
//
// Example: exchange(ctx, in, out, "") after a BatteryStatus broadcast.
func exchange(
	ctx context.Context,
	in net.Listener,
	out net.Listener,
	stdin string,
) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	// Unblock Accept when the deadline passes or the caller cancels.
	go func() {
		<-ctx.Done()
		in.Close()
		out.Close()
	}()

	inErr := make(chan error, 1)
	go func() {
		c, err := in.Accept()
		if err != nil {
			inErr <- err
			return
		}
		defer c.Close()
		_, err = io.WriteString(c, stdin)
		inErr <- err
	}()

	c, err := out.Accept()
	if err != nil {
		return nil, fmt.Errorf("wait for Termux:API on the output socket: %w", errors.Join(err, ctx.Err()))
	}
	defer c.Close()
	reply, err := io.ReadAll(c)
	if err != nil {
		return nil, fmt.Errorf("read the reply: %w", err)
	}
	select {
	case err := <-inErr:
		if err != nil {
			return nil, fmt.Errorf("write the input socket: %w", err)
		}
	default:
		// Termux:API methods without input never connect to it.
	}
	return reply, nil
}
