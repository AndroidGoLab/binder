//go:build linux

package versionaware_test

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/AndroidGoLab/binder/android/media/midi"
	"github.com/AndroidGoLab/binder/binder"
	"github.com/AndroidGoLab/binder/binder/versionaware"
	"github.com/AndroidGoLab/binder/parcel"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type localMidiServer struct {
	midi.IMidiDeviceServer
	token     binder.IBinder
	replyFD   int32
	requestFD int32
	calls     int
}

func (s *localMidiServer) ConnectPorts(_ context.Context, token binder.IBinder, fd int32, _ int32) (int32, error) {
	s.token, s.requestFD = token, fd
	return 17, nil
}

func (s *localMidiServer) OpenInputPort(context.Context, binder.IBinder, int32) (int32, error) {
	s.calls++
	return s.replyFD, nil
}

type localTransferRegistry struct {
	binder.Transport
	reg binder.LocalBinderRegistration
}

func (d *localTransferRegistry) RegisterLocalBinder(_ context.Context, reg binder.LocalBinderRegistration) uintptr {
	d.reg = reg
	return 1
}

func (d *localTransferRegistry) LookupLocalBinder(id parcel.LocalBinderIdentity) binder.LocalBinderRegistration {
	if d.reg.Stub != nil && id.Cookie == 1 && id.Pointer == d.reg.Stub.BinderPtr() {
		return d.reg
	}
	return binder.LocalBinderRegistration{}
}

func (d *localTransferRegistry) UnregisterReceiver(context.Context, uintptr) {
	d.reg = binder.LocalBinderRegistration{}
}

func localMidiEndpoint(t *testing.T, impl *localMidiServer) (*binder.StubBinder, *versionaware.Transport, *localTransferRegistry) {
	t.Helper()
	d := &localTransferRegistry{}
	tr, err := versionaware.NewTransport(t.Context(), d, 34, versionaware.OptionCachePath(""))
	require.NoError(t, err)
	stub := midi.NewMidiDeviceServerStub(impl).AsBinder().(*binder.StubBinder)
	require.NotZero(t, stub.RegisterWithTransport(t.Context(), tr))
	t.Cleanup(func() { require.NoError(t, stub.Release(context.Background())) })
	p := parcel.New()
	require.NoError(t, binder.WriteBinderToParcel(t.Context(), p, stub, tr))
	p.SetPosition(0)
	discovered, err := binder.ReadBinderFromParcel(p, tr, binder.DefaultCallerIdentity())
	require.NoError(t, err)
	require.NoError(t, p.Recycle())
	require.Same(t, stub, discovered)
	return stub, tr, d
}

func TestLocalGeneratedDescriptorTransfer(t *testing.T) {
	t.Parallel()
	for _, direction := range []string{"request", "reply"} {
		t.Run(direction, func(t *testing.T) {
			var pipe [2]int
			require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC|unix.O_NONBLOCK))
			t.Cleanup(func() {
				require.NoError(t, unix.Close(pipe[0]))
				require.NoError(t, unix.Close(pipe[1]))
			})
			impl := &localMidiServer{replyFD: int32(pipe[0])}
			stub, tr, _ := localMidiEndpoint(t, impl)
			proxy := midi.NewMidiDeviceServerProxy(stub)
			if direction == "request" {
				got, err := proxy.ConnectPorts(t.Context(), binder.NewProxyBinder(tr, binder.DefaultCallerIdentity(), 0), int32(pipe[0]), 2)
				require.NoError(t, err)
				require.EqualValues(t, 17, got)
				require.NotNil(t, impl.token)
				require.Zero(t, impl.token.Handle())
				proveLocalPipeTransfer(t, pipe, impl.requestFD)
				return
			}
			fd, err := proxy.OpenInputPort(t.Context(), nil, 2)
			require.NoError(t, err)
			proveLocalPipeTransfer(t, pipe, fd)
		})
	}
}

func proveLocalPipeTransfer(t *testing.T, pipe [2]int, received int32) {
	t.Helper()
	require.NotEqualValues(t, pipe[0], received)
	flags, err := unix.FcntlInt(uintptr(received), unix.F_GETFD, 0)
	require.NoError(t, err)
	require.NotZero(t, flags&unix.FD_CLOEXEC)
	_, err = unix.Write(pipe[1], []byte{7, 9})
	require.NoError(t, err)
	var data [1]byte
	_, err = unix.Read(int(received), data[:])
	require.NoError(t, err)
	require.Equal(t, byte(7), data[0])
	require.NoError(t, unix.Close(int(received)))
	_, err = unix.Read(pipe[0], data[:])
	require.NoError(t, err)
	require.Equal(t, byte(9), data[0])
}

func TestLocalGeneratedForeignNamespaceRejectedBeforeDispatch(t *testing.T) {
	t.Parallel()
	var pipe [2]int
	require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC))
	t.Cleanup(func() { require.NoError(t, unix.Close(pipe[0])); require.NoError(t, unix.Close(pipe[1])) })
	impl := &localMidiServer{replyFD: int32(pipe[0])}
	stub, tr, d := localMidiEndpoint(t, impl)
	foreign, err := versionaware.NewTransport(t.Context(), &localTransferRegistry{}, 34, versionaware.OptionCachePath(""))
	require.NoError(t, err)
	localRaw, err := versionaware.NewTransport(t.Context(), d, 34, versionaware.OptionCachePath(""))
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		source binder.VersionAwareTransport
		valid  bool
	}{
		{"foreign", foreign, false}, {"unbound handle zero", nil, false}, {"canonical wrapper", localRaw, true}, {"inert null", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := parcel.New()
			defer func() { require.NoError(t, p.Recycle()) }()
			p.WriteInterfaceToken(string(midi.DescriptorIMidiDeviceServer))
			switch {
			case tc.source != nil:
				require.NoError(t, binder.WriteBinderToParcel(t.Context(), p, binder.NewProxyBinder(tc.source, binder.DefaultCallerIdentity(), 0), tc.source))
			case !tc.valid:
				p.WriteStrongBinder(0)
			default:
				require.NoError(t, binder.WriteBinderToParcel(t.Context(), p, nil, nil))
			}
			p.WriteInt32(2)
			p.SetPosition(4)
			provenance := p.BinderSerializationContext()
			original := append([]byte(nil), p.Data()...)
			before := impl.calls
			answer, err := stub.Transact(t.Context(), midi.TransactionIMidiDeviceServerOpenInputPort, binder.FlagOneway, p)
			require.Nil(t, answer)
			if !tc.valid {
				require.Error(t, err)
				require.Equal(t, before, impl.calls)
				require.Equal(t, 4, p.Position())
				require.True(t, provenance == p.BinderSerializationContext())
				require.Equal(t, original, p.Data())
				require.Zero(t, p.TargetAPILevel())
				return
			}
			require.NoError(t, err)
			require.Equal(t, before+1, impl.calls)
			require.Equal(t, tr.APILevel(), p.TargetAPILevel())
		})
	}
}

type localDiscardReceiver struct {
	incomingFD int32
	reply      *parcel.Parcel
	err        error
	alias      bool
}

func (*localDiscardReceiver) Descriptor() string { return "test.ILocalDiscard" }

func (r *localDiscardReceiver) OnTransaction(_ context.Context, _ binder.TransactionCode, p *parcel.Parcel) (*parcel.Parcel, error) {
	if offsets := p.Objects(); len(offsets) != 0 {
		r.incomingFD = int32(binary.LittleEndian.Uint32(p.Data()[offsets[0]+8:]))
	}
	if r.alias && r.reply == nil {
		return p, r.err
	}
	return r.reply, r.err
}

func TestLocalDescriptorDiscardPaths(t *testing.T) {
	var pipe [2]int
	require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC))
	t.Cleanup(func() { require.NoError(t, unix.Close(pipe[0])); require.NoError(t, unix.Close(pipe[1])) })
	for _, mode := range []string{"alias", "caller alias", "plain alias", "failed alias", "oneway alias", "handler error", "oneway"} {
		t.Run(mode, func(t *testing.T) {
			var flags binder.TransactionFlags
			receiver := &localDiscardReceiver{}
			switch mode {
			case "alias", "caller alias", "plain alias":
				receiver.alias = true
			case "failed alias", "handler error":
				receiver.alias = mode == "failed alias"
				receiver.err = errors.New("handler error")
			case "oneway alias", "oneway":
				receiver.alias = mode == "oneway alias"
				flags = binder.FlagOneway
			}
			ownedReplyFD := -1
			if !receiver.alias {
				var err error
				ownedReplyFD, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_DUPFD_CLOEXEC, 0)
				require.NoError(t, err)
				wire := parcel.New()
				wire.WriteFileDescriptor(int32(ownedReplyFD))
				receiver.reply = parcel.FromReceivedBytes(wire.Data(), wire.Objects())
				require.NoError(t, wire.Recycle())
			}
			stub := binder.NewStubBinder(receiver)
			require.NotZero(t, stub.RegisterWithTransport(t.Context(), &localTransferRegistry{}))
			t.Cleanup(func() { require.NoError(t, stub.Release(context.Background())) })
			p := parcel.New()
			t.Cleanup(func() { require.NoError(t, p.Recycle()) })
			if mode == "caller alias" {
				receiver.reply = p
			}
			if mode == "plain alias" {
				p.WriteInt32(42)
			} else {
				p.WriteFileDescriptor(int32(pipe[0]))
			}
			reply, err := stub.Transact(t.Context(), binder.FirstCallTransaction, flags, p)
			require.Nil(t, reply)
			switch {
			case receiver.err != nil:
				require.ErrorIs(t, err, receiver.err)
			case receiver.alias && flags == 0:
				require.ErrorContains(t, err, "aliased")
			default:
				require.NoError(t, err)
			}
			if !receiver.alias {
				_, err := unix.FcntlInt(uintptr(ownedReplyFD), unix.F_GETFD, 0)
				require.ErrorIs(t, err, unix.EBADF)
			}
			if mode == "plain alias" {
				p.SetPosition(0)
				got, err := p.ReadInt32()
				require.NoError(t, err)
				require.EqualValues(t, 42, got)
				return
			}
			require.NotEqualValues(t, pipe[0], receiver.incomingFD)
			_, err = unix.FcntlInt(uintptr(receiver.incomingFD), unix.F_GETFD, 0)
			require.ErrorIs(t, err, unix.EBADF)
			p.SetPosition(0)
			fd, err := p.ReadFileDescriptor()
			require.NoError(t, err)
			require.EqualValues(t, pipe[0], fd)
			_, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			require.NoError(t, err)
		})
	}
}

func TestLocalProfiledReplyRequiresOriginalBinderNamespace(t *testing.T) {
	var pipe [2]int
	require.NoError(t, unix.Pipe2(pipe[:], unix.O_CLOEXEC))
	t.Cleanup(func() { require.NoError(t, unix.Close(pipe[0])); require.NoError(t, unix.Close(pipe[1])) })
	for _, name := range []string{"foreign", "unbound", "same owner wrapper", "null", "plain"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			registry := &localTransferRegistry{}
			target, err := versionaware.NewTransport(ctx, registry, 34, versionaware.OptionCachePath(""))
			require.NoError(t, err)
			out := parcel.New()
			t.Cleanup(func() { require.NoError(t, out.Recycle()) })
			var ownedFD = -1
			switch name {
			case "foreign", "same owner wrapper":
				source := registry
				if name == "foreign" {
					source = &localTransferRegistry{}
				}
				sourceTransport, err := versionaware.NewTransport(ctx, source, 34, versionaware.OptionCachePath(""))
				require.NoError(t, err)
				require.NoError(t, binder.WriteBinderToParcel(ctx, out, binder.NewProxyBinder(sourceTransport, binder.DefaultCallerIdentity(), 0), sourceTransport))
			case "unbound":
				out.WriteStrongBinder(0)
			case "null":
				require.NoError(t, binder.WriteBinderToParcel(ctx, out, nil, nil))
			case "plain":
				out.WriteInt32(42)
			}
			rejected := name == "foreign" || name == "unbound"
			if rejected {
				ownedFD, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_DUPFD_CLOEXEC, 0)
				require.NoError(t, err)
				out.WriteFileDescriptor(int32(ownedFD))
				received := parcel.FromReceivedBytes(out.Data(), out.Objects())
				received.SetBinderSerializationContext(out.BinderSerializationContext())
				out = received
			}
			receiver := &localDiscardReceiver{reply: out}
			stub := binder.NewStubBinder(receiver)
			require.NotZero(t, stub.RegisterWithTransport(ctx, target))
			t.Cleanup(func() { require.NoError(t, stub.Release(context.Background())) })
			p := parcel.New()
			t.Cleanup(func() { require.NoError(t, p.Recycle()) })
			originalContext := out.BinderSerializationContext()
			reply, err := stub.Transact(ctx, binder.FirstCallTransaction, 0, p)
			if reply != nil && reply != p && reply != out {
				t.Cleanup(func() { require.NoError(t, reply.Recycle()) })
			}
			if rejected {
				require.ErrorContains(t, err, "namespace")
				require.Nil(t, reply)
				_, err = unix.FcntlInt(uintptr(ownedFD), unix.F_GETFD, 0)
				require.ErrorIs(t, err, unix.EBADF)
				_, err = unix.FcntlInt(uintptr(pipe[0]), unix.F_GETFD, 0)
				require.NoError(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 0, reply.Position())
			require.Equal(t, target.APILevel(), reply.TargetAPILevel())
			if originalContext != nil {
				require.True(t, originalContext == reply.BinderSerializationContext())
			} else {
				require.NotNil(t, reply.BinderSerializationContext())
			}
			if name == "plain" {
				got, err := reply.ReadInt32()
				require.NoError(t, err)
				require.EqualValues(t, 42, got)
				return
			}
			got, err := binder.ReadBinderFromParcel(reply, target, binder.DefaultCallerIdentity())
			require.NoError(t, err)
			if name == "null" {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.Zero(t, got.Handle())
		})
	}
}
