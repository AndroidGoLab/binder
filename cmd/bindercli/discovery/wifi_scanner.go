//go:build linux

package discovery

import (
	"context"
	"fmt"

	"github.com/AndroidGoLab/binder/android/net/wifi/nl80211"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/cmd/bindercli/conn"
	"github.com/AndroidGoLab/binder/servicemanager"
)

// FindWifiScanner resolves the scanner Binder from an existing wificond client interface.
// It does not create an interface or assume the scanner is registered independently.
//
// Example: use interfaceName wlan0 to select it on a device with multiple client interfaces.
func FindWifiScanner(
	ctx context.Context,
	c *conn.Conn,
	serviceName string,
	interfaceName string,
) (binder.IBinder, error) {
	if serviceName == "" {
		serviceName = string(servicemanager.WifiNl80211Service)
	}
	service, err := c.GetService(ctx, serviceName)
	if err != nil {
		return nil, err
	}
	clients, err := nl80211.NewWificondProxy(service).GetClientInterfaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing wificond client interfaces: %w", err)
	}
	if len(clients) == 0 {
		return nil, fmt.Errorf("wificond has no client interfaces")
	}
	if interfaceName == "" && len(clients) > 1 {
		return nil, fmt.Errorf("wificond has %d client interfaces; specify --interface", len(clients))
	}
	for _, clientBinder := range clients {
		if clientBinder == nil {
			continue
		}
		client := nl80211.NewClientInterfaceProxy(clientBinder)
		if interfaceName != "" {
			name, err := client.GetInterfaceName(ctx)
			if err != nil {
				return nil, fmt.Errorf("reading wificond client interface name: %w", err)
			}
			if name != interfaceName {
				continue
			}
		}
		scanner, err := client.GetWifiScannerImpl(ctx)
		if err != nil {
			return nil, fmt.Errorf("getting wificond scanner for interface %q: %w", interfaceName, err)
		}
		if scanner == nil {
			return nil, fmt.Errorf("wificond client interface %q has no scanner", interfaceName)
		}
		return scanner.AsBinder(), nil
	}
	return nil, fmt.Errorf("wificond client interface %q not found", interfaceName)
}
