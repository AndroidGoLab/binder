//go:build linux

package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/stretchr/testify/require"
)

func TestEmittedAdaptiveFDInOut(t *testing.T) {
	fd := &parser.TypeSpecifier{Name: "FileDescriptor"}
	pfd := &parser.TypeSpecifier{Name: "ParcelFileDescriptor"}
	decl := &parser.InterfaceDecl{IntfName: "IRelay", Methods: []*parser.MethodDecl{{
		MethodName: "exchange", ReturnType: fd, Params: []*parser.ParamDecl{
			{ParamName: "state", Type: &parser.TypeSpecifier{Name: "Map", TypeArgs: []*parser.TypeSpecifier{{Name: "String"}, fd}}, Direction: parser.DirectionInOut},
			{ParamName: "maybe", Type: pfd, Direction: parser.DirectionInOut},
			{ParamName: "tail", Type: &parser.TypeSpecifier{Name: "int", IsArray: true}, Direction: parser.DirectionOut},
		},
	}}}
	iface, err := GenerateInterface(decl, "example", "example.IRelay")
	require.NoError(t, err)
	dir := t.TempDir()
	generated := filepath.Join(dir, "relay.go")
	witness := filepath.Join(dir, "relay_test.go")
	require.NoError(t, os.WriteFile(generated, iface, 0600))
	require.NoError(t, os.WriteFile(witness, []byte(adaptiveFDInOutWitness), 0600))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-vet=off", "-p=2", "-count=1", "-v", generated, witness)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

const adaptiveFDInOutWitness = `package example

import (
 "context"
 "testing"

 "github.com/AndroidGoLab/binder/binder"
 "github.com/AndroidGoLab/binder/parcel"
 "github.com/stretchr/testify/require"
 "golang.org/x/sys/unix"
)

type endpoint struct {
 binder.IBinder
 t *testing.T
 fresh [3]int32
 priorMap, priorPFD int32
 omit, null, late, compiled bool
 calls int
}

func (e *endpoint) order() []int {
 if e.compiled { return []int{0,1,2} }
 if e.omit { return []int{0,2} }
 return []int{1,0,2}
}

func (e *endpoint) ResolveMethod(ctx context.Context,d binder.Descriptor,m binder.MethodName)(binder.MethodMetadata,error){
 meta,err:=(*RelayStub)(nil).ResolveMethod(ctx,d,m)
 require.NoError(e.t,err)
 require.Len(e.t,meta.Signature,3)
 order:=e.order()
 signature:=make([]string,len(order))
 for i,index:=range order {signature[i]=meta.Signature[index]}
 meta.Signature=signature
 return meta,nil
}

func (e *endpoint) Transact(_ context.Context,_ binder.TransactionCode,_ binder.TransactionFlags,p *parcel.Parcel)(*parcel.Parcel,error){
 e.calls++
 p.SetPosition(0)
 name,err:=p.ReadInterfaceToken();require.NoError(e.t,err);require.Equal(e.t,DescriptorIRelay,name)
 wire:=parcel.New()
 defer func(){require.NoError(e.t,wire.Recycle())}()
 binder.WriteStatus(wire,nil)
 wire.WriteFileDescriptor(e.fresh[0])
 for _,slot:=range e.order(){
  switch slot {
  case 0:
   count,err:=p.ReadInt32();require.NoError(e.t,err);require.EqualValues(e.t,1,count)
   key,err:=p.ReadString16();require.NoError(e.t,err);require.Equal(e.t,"original",key)
   old,err:=p.ReadFileDescriptor();require.NoError(e.t,err);require.Equal(e.t,e.priorMap,old)
   wire.WriteInt32(1);wire.WriteString16("next");wire.WriteFileDescriptor(e.fresh[1])
  case 1:
   old,err:=p.ReadParcelFileDescriptor();require.NoError(e.t,err);require.Equal(e.t,e.priorPFD,old)
   fd:=e.fresh[2]
   if e.null {fd=parcel.AbsentFileDescriptor}
   wire.WriteParcelFileDescriptor(fd)
  case 2:
   count,err:=p.ReadInt32();require.NoError(e.t,err);require.EqualValues(e.t,1,count)
   if e.late {wire.WriteInt32(1_000_001)} else {wire.WriteInt32(1);wire.WriteInt32(9)}
  }
 }
 require.Equal(e.t,p.Len(),p.Position())
 return parcel.FromReceivedBytes(wire.Data(),wire.Objects()),nil
}

func TestAdapted(t *testing.T){
 for _,mode:=range []string{"omitted","explicit-null","rollback","compiled"} {
  t.Run(mode,func(t *testing.T){
   var pipes [5][2]int
   for i:=range pipes {
    pipe:=&pipes[i]
    require.NoError(t,unix.Pipe2(pipe[:],unix.O_CLOEXEC|unix.O_NONBLOCK))
    t.Cleanup(func(){
     require.NoError(t,unix.Close(pipe[0]))
     if err:=unix.Close(pipe[1]);err!=nil {require.ErrorIs(t,err,unix.EBADF)}
    })
   }
   e:=&endpoint{t:t, fresh:[3]int32{int32(pipes[0][1]),int32(pipes[1][1]),int32(pipes[2][1])},priorMap:int32(pipes[3][1]),priorPFD:int32(pipes[4][1]),omit:mode=="omitted",null:mode=="explicit-null",late:mode=="rollback",compiled:mode=="compiled"}
   preimage:=map[string]int32{"original":e.priorMap}
   got,state,maybe,tail,err:=NewRelayProxy(e).Exchange(t.Context(),preimage,e.priorPFD,1)
   require.Equal(t,1,e.calls)
   require.Equal(t,map[string]int32{"original":e.priorMap},preimage)
   usePipe(t,e.priorMap,pipes[3][0])
   usePipe(t,e.priorPFD,pipes[4][0])
   if e.late {
    require.ErrorContains(t,err,"array count too large")
    require.Equal(t,parcel.AbsentFileDescriptor,got)
    require.Nil(t,tail)
    require.Equal(t,preimage,state)
    require.Equal(t,e.priorPFD,maybe)
    state["identity-control"]=e.priorMap
    require.Contains(t,preimage,"identity-control")
    for _,fd:=range e.fresh {_,err:=unix.FcntlInt(uintptr(fd),unix.F_GETFD,0);require.ErrorIs(t,err,unix.EBADF)}
    return
   }
   require.NoError(t,err)
   require.Equal(t,[]int32{9},tail)
   require.Equal(t,e.fresh[0],got)
   require.Equal(t,map[string]int32{"next":e.fresh[1]},state)
   usePipe(t,got,pipes[0][0]);usePipe(t,state["next"],pipes[1][0])
   switch {
   case e.omit: require.Equal(t,e.priorPFD,maybe)
   case e.null: require.Equal(t,parcel.AbsentFileDescriptor,maybe)
   default: require.Equal(t,e.fresh[2],maybe);usePipe(t,maybe,pipes[2][0])
   }
  })
 }
}

type implementation struct {
 IRelay
 calls int
 state map[string]int32
}

func (s *implementation) Exchange(_ context.Context,state map[string]int32, pfd int32, n int)(int32,map[string]int32,int32,[]int32,error){
 s.calls++
 s.state=state
 return parcel.AbsentFileDescriptor,nil,pfd,make([]int32,n),nil
}

func TestRequestReplacesOwnedMapEntry(t *testing.T){
 var displaced,retained [2]int
 for _,pipe:=range []*[2]int{&displaced,&retained}{
  require.NoError(t,unix.Pipe2(pipe[:],unix.O_CLOEXEC|unix.O_NONBLOCK))
  t.Cleanup(func(){
   require.NoError(t,unix.Close(pipe[0]))
   if err:=unix.Close(pipe[1]);err!=nil {require.ErrorIs(t,err,unix.EBADF)}
  })
 }
 wire:=parcel.New()
 defer func(){require.NoError(t,wire.Recycle())}()
 wire.WriteInterfaceToken(DescriptorIRelay)
 wire.WriteInt32(2)
 wire.WriteString16("duplicate");wire.WriteFileDescriptor(int32(displaced[1]))
 wire.WriteString16("duplicate");wire.WriteFileDescriptor(int32(retained[1]))
 wire.WriteParcelFileDescriptor(parcel.AbsentFileDescriptor)
 wire.WriteInt32(1)
 received:=parcel.FromReceivedBytes(wire.Data(),wire.Objects())
 defer func(){require.NoError(t,received.Recycle())}()
 impl:=&implementation{}
 reply,err:=(&RelayStub{Impl:impl}).OnTransaction(t.Context(),TransactionIRelayExchange,received)
 require.NoError(t,err)
 require.NoError(t,reply.Recycle())
 require.Equal(t,1,impl.calls)
 require.Equal(t,map[string]int32{"duplicate":int32(retained[1])},impl.state)
 _,err=unix.FcntlInt(uintptr(displaced[1]),unix.F_GETFD,0)
 require.ErrorIs(t,err,unix.EBADF)
 usePipe(t,impl.state["duplicate"],retained[0])
}

func usePipe(t *testing.T,fd int32,read int){
 t.Helper()
 _,err:=unix.Write(int(fd),[]byte{7});require.NoError(t,err)
 var value [1]byte
 _,err=unix.Read(read,value[:]);require.NoError(t,err)
 require.Equal(t,byte(7),value[0])
}
`
