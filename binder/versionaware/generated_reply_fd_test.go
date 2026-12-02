//go:build linux

package versionaware_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/AndroidGoLab/binder/android/app"
	"github.com/AndroidGoLab/binder/android/media/midi"
	androidos "github.com/AndroidGoLab/binder/android/os"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type wallpaperReplyServer struct {
	app.IWallpaperManager
	fd     int32
	bundle androidos.Bundle
	err    error
}

func (s wallpaperReplyServer) GetWallpaper(context.Context, string, app.IWallpaperManagerCallback, int32) (int32, androidos.Bundle, error) {
	return s.fd, s.bundle, s.err
}

type observedWallpaperEndpoint struct {
	binder.IBinder
	t            *testing.T
	mapped       bool
	releaseStdin bool
	receivedFD   int32
}

func (e *observedWallpaperEndpoint) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	metadata, err := e.IBinder.ResolveMethod(ctx, descriptor, method)
	if err == nil && e.mapped {
		// Model an endpoint without either int slot. Keeping one would be
		// ambiguous: the compiled which and user ID have the same type.
		metadata.Signature = []string{"Ljava/lang/String;", "Landroid/app/IWallpaperManagerCallback;", "Landroid/os/Bundle;"}
	}
	return metadata, err
}

func (e *observedWallpaperEndpoint) Transact(ctx context.Context, code binder.TransactionCode, flags binder.TransactionFlags, data *parcel.Parcel) (*parcel.Parcel, error) {
	if e.releaseStdin {
		require.NoError(e.t, unix.Close(0))
	}
	if e.mapped {
		e.supplyCompiledWallpaperDefaults(data)
	}
	reply, err := e.IBinder.Transact(ctx, code, flags, data)
	if err != nil || reply == nil || len(reply.Objects()) == 0 {
		return reply, err
	}
	// Inspect the recipient number via a borrowed view; leave actual ownership
	// with the ordinary reply, not the observer.
	view := parcel.FromBytes(reply.Data())
	defer func() { require.NoError(e.t, view.Recycle()) }()
	view.SetPosition(int(reply.Objects()[0]))
	e.receivedFD, err = view.ReadFileDescriptor()
	require.NoError(e.t, err)
	return reply, nil
}

func (e *observedWallpaperEndpoint) supplyCompiledWallpaperDefaults(data *parcel.Parcel) {
	e.t.Helper()
	data.SetPosition(0)
	token, err := data.ReadInterfaceToken()
	require.NoError(e.t, err)
	require.Equal(e.t, app.DescriptorIWallpaperManager, token)
	pkg, err := data.ReadString16()
	require.NoError(e.t, err)
	require.Equal(e.t, "example", pkg)
	callback, err := binder.ReadBinderFromParcel(data, e.Transport(), e.Identity())
	require.NoError(e.t, err)
	require.Nil(e.t, callback)
	require.Equal(e.t, data.Len(), data.Position())
	// Bridge the valid adapted request to the ordinary generated local stub,
	// supplying defaults for the fields absent from the negotiated layout.
	data.WriteInt32(1)
	data.WriteInt32(e.Identity().UserID)
}

func (e *observedWallpaperEndpoint) ProtocolCapabilities() binder.ProtocolCapabilities {
	return binder.ProtocolCapabilitiesFromBinder(e.IBinder)
}

func observedWallpaperProxy(t *testing.T, impl wallpaperReplyServer, mapped, releaseStdin bool) (*app.WallpaperManagerProxy, *observedWallpaperEndpoint) {
	t.Helper()
	transport, err := versionaware.NewTransport(t.Context(), &localTransferRegistry{}, 34, versionaware.OptionCachePath(""))
	require.NoError(t, err)
	stub := app.NewWallpaperManagerStub(impl).AsBinder().(*binder.StubBinder)
	require.NotZero(t, stub.RegisterWithTransport(t.Context(), transport))
	t.Cleanup(func() { require.NoError(t, stub.Release(context.Background())) })
	endpoint := &observedWallpaperEndpoint{IBinder: stub, t: t, mapped: mapped, releaseStdin: releaseStdin, receivedFD: -1}
	return app.NewWallpaperManagerProxy(endpoint), endpoint
}

func wallpaperReplyBundle(deep bool) androidos.Bundle {
	var bundle androidos.Bundle
	var value parcel.Value = parcel.StringValue("screen")
	if deep {
		// Use ordinary values accepted by the writer but beyond the read bound.
		for range 100 {
			value = parcel.ListValue{value}
		}
	}
	bundle.Put("name", value)
	return bundle
}

func TestGeneratedWallpaperDescriptorReplyOwnership(t *testing.T) {
	for _, name := range []string{"success", "late", "mapped-late", "status", "null"} {
		t.Run(name, func(t *testing.T) {
			var fds [2]int
			require.NoError(t, unix.Pipe2(fds[:], unix.O_CLOEXEC|unix.O_NONBLOCK))
			t.Cleanup(func() { require.NoError(t, unix.Close(fds[0])); require.NoError(t, unix.Close(fds[1])) })
			late := name == "late" || name == "mapped-late"
			impl := wallpaperReplyServer{fd: int32(fds[0]), bundle: wallpaperReplyBundle(late)}
			if name == "status" {
				impl.err = errors.New("test service refusal")
			}
			if name == "null" {
				impl.fd = -1
			}
			proxy, endpoint := observedWallpaperProxy(t, impl, name == "mapped-late", false)
			fd, bundle, err := proxy.GetWallpaper(t.Context(), "example", nil, 1)
			switch {
			case late:
				require.ErrorContains(t, err, "nested deeper")
				require.GreaterOrEqual(t, endpoint.receivedFD, int32(0))
				_, fdErr := unix.FcntlInt(uintptr(endpoint.receivedFD), unix.F_GETFD, 0)
				if fdErr == nil {
					t.Cleanup(func() { require.NoError(t, unix.Close(int(endpoint.receivedFD))) })
				}
				require.ErrorIs(t, fdErr, unix.EBADF)
				require.Negative(t, fd)
			case name == "status":
				require.ErrorContains(t, err, "test service refusal")
				require.Negative(t, endpoint.receivedFD)
				require.Negative(t, fd)
			default:
				require.NoError(t, err)
				value, ok := bundle.Get("name")
				require.True(t, ok)
				require.Equal(t, parcel.StringValue("screen"), value)
				if name == "null" {
					require.Negative(t, fd)
					break
				}
				require.Equal(t, endpoint.receivedFD, fd)
				proveLocalPipeTransfer(t, fds, fd)
				return
			}
			_, err = unix.Write(fds[1], []byte{7})
			require.NoError(t, err)
			var data [1]byte
			_, err = unix.Read(fds[0], data[:])
			require.NoError(t, err)
			require.Equal(t, byte(7), data[0])
		})
	}
}

func TestGeneratedWallpaperReleasesDescriptorZero(t *testing.T) {
	const child = "BINDER_WALLPAPER_FD_ZERO_CHILD"
	if os.Getenv(child) != "yes" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestGeneratedWallpaperReleasesDescriptorZero$")
		cmd.Env = append(os.Environ(), child+"=yes")
		cmd.Stdin = os.Stdin
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}

	var fds [2]int
	require.NoError(t, unix.Pipe2(fds[:], unix.O_CLOEXEC|unix.O_NONBLOCK))
	require.Positive(t, fds[0])
	t.Cleanup(func() { require.NoError(t, unix.Close(fds[0])); require.NoError(t, unix.Close(fds[1])) })
	proxy, endpoint := observedWallpaperProxy(t, wallpaperReplyServer{fd: int32(fds[0]), bundle: wallpaperReplyBundle(true)}, false, true)
	fd, _, err := proxy.GetWallpaper(t.Context(), "example", nil, 1)
	require.ErrorContains(t, err, "nested deeper")
	require.Zero(t, endpoint.receivedFD)
	_, err = unix.FcntlInt(0, unix.F_GETFD, 0)
	require.ErrorIs(t, err, unix.EBADF)
	require.Negative(t, fd)
	_, err = unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0)
	require.NoError(t, err)
}

type borrowedMidiReply struct {
	binder.IBinder
	fd int32
}

func (borrowedMidiReply) Transport() binder.VersionAwareTransport { return nil }

func (e borrowedMidiReply) ResolveMethod(ctx context.Context, descriptor binder.Descriptor, method binder.MethodName) (binder.MethodMetadata, error) {
	return (*midi.MidiDeviceServerStub)(nil).ResolveMethod(ctx, descriptor, method)
}

func (e borrowedMidiReply) Transact(context.Context, binder.TransactionCode, binder.TransactionFlags, *parcel.Parcel) (*parcel.Parcel, error) {
	reply := parcel.New()
	binder.WriteStatus(reply, nil)
	reply.WriteFileDescriptor(e.fd)
	reply.SetPosition(0)
	return reply, nil
}

func TestGeneratedRawDescriptorRejectsBorrowedReply(t *testing.T) {
	var fds [2]int
	require.NoError(t, unix.Pipe2(fds[:], unix.O_CLOEXEC|unix.O_NONBLOCK))
	t.Cleanup(func() { require.NoError(t, unix.Close(fds[0])); require.NoError(t, unix.Close(fds[1])) })
	proxy := midi.NewMidiDeviceServerProxy(borrowedMidiReply{fd: int32(fds[0])})
	fd, err := proxy.OpenInputPort(t.Context(), nil, 1)
	require.ErrorContains(t, err, "was not received")
	require.Negative(t, fd)
	_, err = unix.Write(fds[1], []byte{7})
	require.NoError(t, err)
	var data [1]byte
	_, err = unix.Read(fds[0], data[:])
	require.NoError(t, err)
	require.Equal(t, byte(7), data[0])
}
