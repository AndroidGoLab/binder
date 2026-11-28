//go:build linux

// Binder proxy daemon — runs on an Android device, listens on TCP,
// forwards binder transactions from host-side clients and serves their
// command sessions (programs, shells, service shell commands). When a
// client disconnects from a service shell command (`_CMD`), the
// service's stdin is closed and its remaining output is drained and
// discarded, so the service's binder call can finish.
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

func run(ctx context.Context, listenAddr string) error {
	daemon, err := proxy.NewDaemon(ctx, proxy.DaemonOptionListenAddr(listenAddr))
	if err != nil {
		return fmt.Errorf("creating daemon: %w", err)
	}
	defer daemon.Close(ctx)

	return daemon.Serve(ctx)
}
