package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

func TestEmittedByValueNativeFDOwnership(t *testing.T) {
	decl := &parser.InterfaceDecl{IntfName: "INativeResult", Methods: []*parser.MethodDecl{{
		MethodName: "capture", ReturnType: &parser.TypeSpecifier{Name: "Captured"},
		Params: []*parser.ParamDecl{{ParamName: "validation", Type: &parser.TypeSpecifier{Name: "Validation"}, Direction: parser.DirectionOut}},
	}}}
	source, err := GenerateInterface(decl, "example", "example.INativeResult")
	require.NoError(t, err)
	dir := t.TempDir()
	generated := filepath.Join(dir, "native.go")
	witness := filepath.Join(dir, "native_test.go")
	require.NoError(t, os.WriteFile(generated, source, 0600))
	require.NoError(t, os.WriteFile(witness, []byte(nativeReplyFDWitness), 0600))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=2", "-v", generated, witness)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

const nativeReplyFDWitness = `package example

import (
 "context"
 "errors"
 "testing"

 "github.com/AndroidGoLab/binder/android/gui"
 "github.com/AndroidGoLab/binder/binder"
 "github.com/AndroidGoLab/binder/parcel"
 "github.com/stretchr/testify/require"
 "golang.org/x/sys/unix"
)

type Captured = gui.ScreenCaptureResults
type Validation struct{}
func (*Validation) UnmarshalParcel(p *parcel.Parcel) error {
 ok,err:=p.ReadBool()
 if err!=nil{return err}
 if !ok{return errors.New("later value rejected")}
 return nil
}
func (*Validation) MarshalParcel(context.Context,*parcel.Parcel) error {return nil}

type endpoint struct{ binder.IBinder; reply *parcel.Parcel }
func (e endpoint) ResolveMethod(ctx context.Context,d binder.Descriptor,m binder.MethodName)(binder.MethodMetadata,error){return (*NativeResultStub)(nil).ResolveMethod(ctx,d,m)}
func (e endpoint) Transport() binder.VersionAwareTransport{return nil}
func (e endpoint) Identity() binder.CallerIdentity{return binder.CallerIdentity{}}
func (e endpoint) Transact(context.Context,binder.TransactionCode,binder.TransactionFlags,*parcel.Parcel)(*parcel.Parcel,error){return e.reply,nil}

func TestNativeReply(t *testing.T){
 for _,accept:=range []bool{false,true}{
  t.Run(map[bool]string{false:"later-rejection",true:"success"}[accept],func(t *testing.T){
   var pipe [2]int
   require.NoError(t,unix.Pipe2(pipe[:],unix.O_CLOEXEC|unix.O_NONBLOCK))
   t.Cleanup(func(){require.NoError(t,unix.Close(pipe[1]))})
   wire:=parcel.New()
   defer func(){require.NoError(t,wire.Recycle())}()
   binder.WriteStatus(wire,nil)
   wire.WriteInt32(1) // Non-null capture.
   wire.WriteBool(false) // No graphics buffer.
   wire.WriteBool(true) // Fence-only capture.
   wire.WriteInt32(4);wire.WriteInt32(1);wire.WriteInt32(0)
   wire.WriteFileDescriptor(int32(pipe[0]))
   wire.WriteBool(false);wire.WriteBool(false);wire.WriteUint32(0)
   wire.WriteBool(false);wire.WriteFloat32(1) // Legacy optional trailer.
   wire.WriteInt32(1);wire.WriteBool(accept)
   got,_,err:=NewNativeResultProxy(endpoint{reply:parcel.FromReceivedBytes(wire.Data(),wire.Objects())}).Capture(t.Context())
   if !accept {
    require.ErrorContains(t,err,"later value rejected")
    require.Zero(t,got)
    _,fdErr:=unix.FcntlInt(uintptr(pipe[0]),unix.F_GETFD,0)
    if fdErr==nil{t.Cleanup(func(){require.NoError(t,unix.Close(pipe[0]))})}
    require.ErrorIs(t,fdErr,unix.EBADF)
    return
   }
   require.NoError(t,err)
   require.Equal(t,int32(pipe[0]),got.FenceFD)
   _,err=unix.Write(pipe[1],[]byte{7});require.NoError(t,err)
   var seen [1]byte
   _,err=unix.Read(int(got.FenceFD),seen[:]);require.NoError(t,err)
   require.Equal(t,byte(7),seen[0])
   require.NoError(t,got.Close())
   _,err=unix.FcntlInt(uintptr(pipe[0]),unix.F_GETFD,0)
   require.ErrorIs(t,err,unix.EBADF)
  })
 }
}
`
