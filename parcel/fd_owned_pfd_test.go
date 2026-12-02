//go:build unix

package parcel

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type custodyOwnedPFD struct {
	policy ParcelFileDescriptorFraming
	fd     int32
}

func (o *custodyOwnedPFD) DecodeFDs(_ *Parcel, r SemanticFDReader) error {
	fd, err := r.TakeOwnedParcelFileDescriptor(o.policy)
	o.fd = fd
	return err
}
func (o *custodyOwnedPFD) ReleaseFDDecode() error {
	if o.fd == AbsentFileDescriptor {
		return nil
	}
	return closeFileDescriptor(o.fd)
}

func TestSemanticOwnedPFDPrimaryAndComm(t *testing.T) {
	for _, received := range []bool{false, true} {
		name := "borrowed"
		if received {
			name = "received"
		}
		t.Run(name, func(t *testing.T) {
			primary, _ := fdDecodePipe(t)
			comm, _ := fdDecodePipe(t)
			wire := New()
			wire.WriteInt32(1)
			wire.WriteInt32(1)
			wire.WriteFileDescriptor(primary)
			wire.WriteFileDescriptor(comm)
			p := wire
			if received {
				p = FromReceivedBytes(wire.Data(), wire.Objects())
			} else {
				raw, err := p.ReadParcelFileDescriptor()
				require.NoError(t, err)
				require.Equal(t, primary, raw)
				p.SetPosition(0)
				guard := p.BeginTypedFDDecode()
				err = p.DecodeFDSemanticOwner(&custodyOwnedPFD{policy: PFDRequiredBinary})
				require.Error(t, err)
				guard.Finish(&err)
				p.SetPosition(0)
			}
			o := &custodyOwnedPFD{policy: PFDRequiredBinary}
			require.NoError(t, p.DecodeFDSemanticOwner(o))
			requireDecodeFD(t, o.fd, true)
			if received {
				require.Equal(t, primary, o.fd)
				requireDecodeFD(t, comm, false)
			} else {
				require.NotEqual(t, primary, o.fd)
				flags, err := unix.FcntlInt(uintptr(o.fd), unix.F_GETFD, 0)
				require.NoError(t, err)
				require.NotZero(t, flags&unix.FD_CLOEXEC)
			}
			require.NoError(t, p.Recycle())
			requireDecodeFD(t, o.fd, true)
			require.NoError(t, o.ReleaseFDDecode())
			requireDecodeFD(t, o.fd, false)
			requireDecodeFD(t, primary, !received)
			requireDecodeFD(t, comm, !received)
		})
	}
}

func TestSemanticOwnedPFDFramingPolicy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		policy    ParcelFileDescriptorFraming
		wantError bool
	}{
		{"standard null", PFDStandard, false}, {"required null", PFDRequiredBinary, true}, {"unknown", 99, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New()
			p.WriteInt32(0)
			o := &custodyOwnedPFD{policy: tc.policy}
			err := p.DecodeFDSemanticOwner(o)
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, AbsentFileDescriptor, o.fd)
			if tc.policy == 99 {
				require.Zero(t, p.Position())
			}
			require.NoError(t, p.Recycle())
		})
	}
}
