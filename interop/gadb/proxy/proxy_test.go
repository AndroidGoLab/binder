package proxy_test

import (
	"context"
	"testing"

	"github.com/electricbubble/gadb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/interop/gadb/proxy"
	"github.com/AndroidGoLab/binder/parcel"
)

const testDeviceSerial = "41041JEKB08092"

// requireADB skips the test if the ADB server is not reachable
// or no devices are connected.
func requireADB(t *testing.T) {
	t.Helper()
	client, err := gadb.NewClient()
	if err != nil {
		t.Skipf("ADB server not available: %v", err)
	}
	devices, err := client.DeviceList()
	if err != nil || len(devices) == 0 {
		t.Skipf("no ADB devices connected")
	}
}

func TestSession(t *testing.T) {
	requireADB(t)

	ctx := context.Background()

	session, err := proxy.NewSession(ctx, testDeviceSerial)
	require.NoError(t, err, "NewSession must succeed")
	defer func() {
		require.NoError(t, session.Close(ctx))
	}()

	transport := session.Transport()
	require.NotNil(t, transport)

	const smDescriptor = "android.os.IServiceManager"

	// Verify basic connectivity with INTERFACE_TRANSACTION (fixed code).
	t.Run("InterfaceTransaction", func(t *testing.T) {
		data := parcel.New()
		defer
		// Assert request disposal even when the descriptor probe fails.
		//
		// Example: report cleanup without hiding a failed transaction.
		func() { assert.NoError(t, data.Recycle(), "recycling interface probe request") }()

		reply, err := transport.Transact(
			ctx, smDescriptor,
			uint32(binder.InterfaceTransaction), 0, data,
		)
		if reply != nil && reply != data {
			defer
			// Assert disposal of the distinct reply on every return.
			//
			// Example: an undecodable descriptor still releases its reply.
			func() { assert.NoError(t, reply.Recycle(), "recycling interface probe reply") }()
		}
		require.NoError(t, err, "INTERFACE_TRANSACTION must succeed")
		require.True(t, reply != nil && reply != data, "INTERFACE_TRANSACTION must return a distinct reply")

		desc, err := reply.ReadString16()
		require.NoError(t, err)
		assert.Equal(t, smDescriptor, desc,
			"ServiceManager must report its own descriptor")
	})

	// List services by probing candidate codes for listServices.
	// The code is FirstCallTransaction + N where N varies by device
	// revision. We try all candidates and use the first that succeeds.
	t.Run("ListServices", func(t *testing.T) {
		const dumpFlagPriorityAll = int32(1 | 2 | 4 | 8)

		var services []string
		found := false

		for offset := uint32(0); offset <= 13 && !found; offset++ {
			code := uint32(binder.FirstCallTransaction) + offset

			data := parcel.New()
			data.WriteInterfaceToken(smDescriptor)
			data.WriteInt32(dumpFlagPriorityAll)

			reply, err := transport.Transact(ctx, smDescriptor, code, 0, data)
			assert.NoError(t, data.Recycle(), "recycling listServices request")
			if err != nil || reply == nil || reply == data {
				if reply != nil && reply != data {
					assert.NoError(t, reply.Recycle(), "recycling failed listServices reply")
				}
				continue
			}

			status, err := reply.ReadInt32()
			if err != nil || status != 0 {
				assert.NoError(t, reply.Recycle(), "recycling listServices reply")
				continue
			}

			count, err := reply.ReadInt32()
			if err != nil || count < 100 {
				assert.NoError(t, reply.Recycle(), "recycling listServices reply")
				continue
			}

			t.Logf("listServices resolved to code %d (offset %d), count=%d", code, offset, count)

			for i := int32(0); i < count; i++ {
				name, err := reply.ReadString16()
				if err != nil {
					break
				}
				services = append(services, name)
			}
			assert.NoError(t, reply.Recycle(), "recycling listServices reply")
			found = true
		}

		require.True(t, found, "must find a working listServices code")
		t.Logf("found %d services", len(services))
		assert.Greater(t, len(services), 100,
			"should have >100 services on a real device")

		// Log first few for inspection.
		for i, name := range services {
			if i >= 5 {
				break
			}
			t.Logf("  service[%d]: %s", i, name)
		}
	})
}
