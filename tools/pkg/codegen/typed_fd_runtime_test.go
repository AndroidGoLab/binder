package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

func TestGeneratedFDOwnership(t *testing.T) {
	fd := &parser.TypeSpecifier{Name: "FileDescriptor"}
	pfd := &parser.TypeSpecifier{Name: "ParcelFileDescriptor"}
	numbers := &parser.TypeSpecifier{Name: "int", IsArray: true}
	decl := &parser.InterfaceDecl{IntfName: "IFDs", Methods: []*parser.MethodDecl{
		{MethodName: "exchange", ReturnType: pfd, Params: []*parser.ParamDecl{
			{ParamName: "input", Type: fd, Direction: parser.DirectionInOut},
			{ParamName: "result", Type: pfd, Direction: parser.DirectionOut},
			{ParamName: "numbers", Type: numbers, Direction: parser.DirectionOut},
		}},
	}}
	source, err := GenerateInterface(decl, "example", "example.IFDs")
	require.NoError(t, err)
	dir := t.TempDir()
	generated := filepath.Join(dir, "fds.go")
	witness := filepath.Join(dir, "fds_test.go")
	require.NoError(t, os.WriteFile(generated, source, 0600))
	require.NoError(t, os.WriteFile(witness, []byte(typedFDWitness), 0600))
	command := exec.CommandContext(t.Context(), "go", "test", "-p=1", "-v", generated, witness)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

const typedFDWitness = `package example

import (
 "context"
 "errors"
 "io"
 "testing"

 "github.com/AndroidGoLab/binder/binder"
 "github.com/AndroidGoLab/binder/parcel"
 "github.com/stretchr/testify/require"
 "golang.org/x/sys/unix"
)

type registry struct{
 binder.Transport
 reg binder.LocalBinderRegistration
}
func (r *registry) RegisterLocalBinder(_ context.Context, reg binder.LocalBinderRegistration) uintptr {
 r.reg=reg
 return 1
}
func (r *registry) LookupLocalBinder(id parcel.LocalBinderIdentity) binder.LocalBinderRegistration {
 if r.reg.Stub!=nil && id.Cookie==1 && id.Pointer==r.reg.Stub.BinderPtr(){return r.reg}
 return binder.LocalBinderRegistration{}
}
func (r *registry) UnregisterReceiver(context.Context,uintptr) {r.reg=binder.LocalBinderRegistration{}}

type implementation struct {
 t *testing.T
 read, write int32
 calls int
 failure error
 retained int32
}
func (s *implementation) Exchange(_ context.Context, input int32, n int) (int32,int32,int32,[]int32,error) {
 s.calls++
 require.NotEqual(s.t,s.write,input)
 s.retained=input
 require.Equal(s.t,1,n)
 return -1,s.write,s.read,[]int32{42},s.failure
}

func TestGeneratedTransfer(t *testing.T) {
 for _,name:= range []string{"late-request","success","business-error"} {
  t.Run(name,func(t *testing.T) {
   var pipe [2]int
   require.NoError(t,unix.Pipe2(pipe[:],unix.O_CLOEXEC|unix.O_NONBLOCK))
   defer func(){require.NoError(t,unix.Close(pipe[0]))}()
   senderOpen:=true
   defer func(){if senderOpen {require.NoError(t,unix.Close(pipe[1]))}}()
   impl:=&implementation{t:t,read:int32(pipe[0]),write:int32(pipe[1])}
   if name=="business-error" {impl.failure=errors.New("business failure")}
   stub:=NewFDsStub(impl).AsBinder().(*binder.StubBinder)
   tr:=&registry{}
   require.NotZero(t,stub.RegisterWithTransport(t.Context(),tr))
   defer func(){require.NoError(t,stub.Release(t.Context()))}()
   if name=="late-request" {
    data:=parcel.New()
    defer func(){require.NoError(t,data.Recycle())}()
    data.WriteInterfaceToken(DescriptorIFDs)
    data.WriteFileDescriptor(int32(pipe[1]))
    data.WriteInt32(1_000_001)
    reply,err:=stub.Transact(t.Context(),TransactionIFDsExchange,0,data)
    require.Nil(t,reply)
    require.ErrorContains(t,err,"out array length too large")
    require.Zero(t,impl.calls)
    _,err=unix.Write(pipe[1],[]byte{5});require.NoError(t,err)
    var before [1]byte
    _,err=unix.Read(pipe[0],before[:]);require.NoError(t,err)
    require.Equal(t,byte(5),before[0])
    require.NoError(t,unix.Close(pipe[1])); senderOpen=false
    var b [1]byte
    n,err:=unix.Read(pipe[0],b[:]);if err==nil&&n==0{err=io.EOF}
    require.ErrorIs(t,err,io.EOF)
    return
   }
   fd, same, out, numbers, err:=NewFDsProxy(stub).Exchange(t.Context(),int32(pipe[1]),1)
   require.Equal(t,1,impl.calls)
   defer func(){require.NoError(t,unix.Close(int(impl.retained)))}()
   if impl.failure!=nil {
    require.ErrorContains(t,err,"business failure")
    require.Negative(t,fd)
    require.Negative(t,out)
    require.Equal(t,int32(pipe[1]),same)
    _,err=unix.Write(int(impl.retained),[]byte{6});require.NoError(t,err)
    var after [1]byte
    _,err=unix.Read(pipe[0],after[:]);require.NoError(t,err)
    require.Equal(t,byte(6),after[0])
    return
   }
   require.NoError(t,err)
   require.Negative(t,fd)
   require.Equal(t,[]int32{42},numbers)
   require.NotEqual(t,int32(pipe[1]),same)
   require.NotEqual(t,int32(pipe[0]),out)
   _,err=unix.Write(int(same),[]byte{7});require.NoError(t,err)
   var b [1]byte
   _,err=unix.Read(int(out),b[:]);require.NoError(t,err);require.Equal(t,byte(7),b[0])
   require.NoError(t,unix.Close(int(same)));require.NoError(t,unix.Close(int(out)))
   _,err=unix.Write(pipe[1],[]byte{9});require.NoError(t,err)
  })
 }
}
`
