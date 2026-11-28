//go:build linux

// Binder proxy daemon — runs on an Android device, listens on TCP and
// forwards binder transactions from host-side clients; on the same
// listener it runs host-requested programs, an interactive shell and
// service shell commands (`_CMD`), all as the daemon's own user
// (proxy.RunCommand / proxy.CommandRequest; disconnect semantics are in
// the command-session protocol doc in interop/gadb/proxy/command.go).
//
// Build:
//
//	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o build/binder-proxyd ./cmd/binder-proxyd/
//	adb push build/binder-proxyd /data/local/tmp/ && adb shell /data/local/tmp/binder-proxyd
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/AndroidGoLab/binder/interop/gadb/proxy"
)

// main parses -listen and runs the daemon until SIGINT or SIGTERM.
//
// Example: `adb shell /data/local/tmp/binder-proxyd -listen 0.0.0.0:7100`.
func main() {
	listenAddr := flag.String("listen", ":7100", "TCP address to listen on; an empty host (the default) or 0.0.0.0 listens on all interfaces, 127.0.0.1 on loopback only")
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, *listenAddr); err != nil {
		fmt.Fprintf(os.Stderr, "binder-proxyd: %v\n", err)
		os.Exit(1)
	}
}

// run creates the daemon on listenAddr and serves until ctx ends.
//
// Example: run(ctx, ":7100").
func run(
	ctx context.Context,
	listenAddr string,
) error {
	daemon, err := proxy.NewDaemon(ctx, proxy.DaemonOptionListenAddr(listenAddr))
	if err != nil {
		return fmt.Errorf("creating daemon: %w", err)
	}
	defer daemon.Close(ctx)

	return daemon.Serve(ctx)
}
