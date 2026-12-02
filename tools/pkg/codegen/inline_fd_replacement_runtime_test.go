//go:build linux

package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AndroidGoLab/binder/tools/pkg/parser"
	"github.com/AndroidGoLab/binder/tools/pkg/resolver"
	"github.com/stretchr/testify/require"
)

func TestEmittedInlineFDReplacement(t *testing.T) {
	dir := t.TempDir()
	capture := &parser.FieldDecl{FieldName: "capture", Type: &parser.TypeSpecifier{Name: "ScreenCaptureResults"}}
	tail := &parser.FieldDecl{FieldName: "tail", Type: &parser.TypeSpecifier{Name: "int"}}
	label := &parser.FieldDecl{FieldName: "tail", Type: &parser.TypeSpecifier{Name: "String"}}
	sized, err := GenerateParcelable(&parser.ParcelableDecl{ParcName: "Sized", Fields: []*parser.FieldDecl{capture, label}}, "example", "example.Sized")
	require.NoError(t, err)
	choice, err := GenerateUnion(&parser.UnionDecl{UnionName: "Choice", Fields: []*parser.FieldDecl{capture}}, "example", "example.Choice")
	require.NoError(t, err)
	unionHolder, err := GenerateParcelable(&parser.ParcelableDecl{ParcName: "UnionHolder", Fields: []*parser.FieldDecl{{FieldName: "choice", Type: &parser.TypeSpecifier{Name: "Choice"}}, label}}, "example", "example.UnionHolder")
	require.NoError(t, err)
	registry := resolver.NewTypeRegistry()
	registry.RegisterInPackage("example.ScreenCaptureResults", "example", &parser.ParcelableDecl{ParcName: "ScreenCaptureResults", NativeParcelable: true})
	java, err := GenerateParcelable(&parser.ParcelableDecl{ParcName: "Java", Fields: []*parser.FieldDecl{label}, JavaWireFormat: []parser.JavaWireField{
		{Name: "capture", WriteMethod: "delegate", GoType: "example.ScreenCaptureResults"},
		{Name: "tail", WriteMethod: "string16"},
	}}, "example", "example.Java", WithRegistry(registry), WithCurrentPkg("example"))
	require.NoError(t, err)
	creatorList, err := GenerateParcelable(&parser.ParcelableDecl{ParcName: "CreatorList", Fields: []*parser.FieldDecl{tail}, JavaWireFormat: []parser.JavaWireField{
		{Name: "captures", WriteMethod: "typed_list", GoType: "example.ScreenCaptureResults"},
		{Name: "tail", WriteMethod: "int32"},
	}}, "example", "example.CreatorList", WithRegistry(registry), WithCurrentPkg("example"))
	require.NoError(t, err)
	oldSized, err := GenerateParcelable(&parser.ParcelableDecl{ParcName: "OldSized", Fields: []*parser.FieldDecl{{FieldName: "child", Type: &parser.TypeSpecifier{Name: "Sized"}}}}, "example", "example.OldSized")
	require.NoError(t, err)
	primitives, err := GenerateParcelable(&parser.ParcelableDecl{
		ParcName: "Primitives", Fields: []*parser.FieldDecl{{FieldName: "head", Type: &parser.TypeSpecifier{Name: "int"}}, tail},
		JavaWireFormat: []parser.JavaWireField{{Name: "head", WriteMethod: "int32"}, {Name: "tail", WriteMethod: "int32"}},
	}, "example", "example.Primitives")
	require.NoError(t, err)
	args := []string{"test", "-p=2", "-count=1", "-v"}
	for name, data := range map[string][]byte{"sized.go": sized, "union.go": choice, "union_holder.go": unionHolder, "java.go": java, "creator_list.go": creatorList, "old.go": oldSized, "primitives.go": primitives, "replace_test.go": []byte(inlineFDReplacementWitness)} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, data, 0600))
		args = append(args, path)
	}
	cmd := exec.CommandContext(t.Context(), "go", args...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	t.Logf("%s", out)
}

const inlineFDReplacementWitness = `package example

import (
 "testing"

 "github.com/AndroidGoLab/binder/android/gui"
 "github.com/AndroidGoLab/binder/parcel"
 "github.com/stretchr/testify/require"
 "golang.org/x/sys/unix"
)

type ScreenCaptureResults = gui.ScreenCaptureResults

func writeCapture(p *parcel.Parcel, fd int) {
 p.WriteBool(false)
 p.WriteBool(true)
 p.WriteInt32(4);p.WriteInt32(1);p.WriteInt32(0)
 p.WriteFileDescriptor(int32(fd))
 p.WriteBool(false);p.WriteBool(false);p.WriteUint32(0)
 p.WriteBool(false);p.WriteFloat32(1)
}

func readOwnedCapture(t *testing.T, fd int) (c ScreenCaptureResults) {
 wire:=parcel.New();defer func(){require.NoError(t,wire.Recycle())}()
 writeCapture(wire,fd)
 received:=parcel.FromReceivedBytes(wire.Data(),wire.Objects());defer func(){require.NoError(t,received.Recycle())}()
 require.NoError(t,c.UnmarshalParcel(received))
 return
}

func TestOlderNestedSizePreservesOmittedField(t *testing.T) {
 var next [2]int;require.NoError(t,unix.Pipe2(next[:],unix.O_CLOEXEC|unix.O_NONBLOCK));defer unix.Close(next[1])
 p:=parcel.New();defer func(){require.NoError(t,p.Recycle())}()
 outer:=parcel.WriteParcelableHeader(p);p.WriteInt32(1)
 inner:=parcel.WriteParcelableHeader(p);p.WriteInt32(1);writeCapture(p,next[0])
 parcel.WriteParcelableFooter(p,inner);parcel.WriteParcelableFooter(p,outer)
 received:=parcel.FromReceivedBytes(p.Data(),p.Objects());defer func(){require.NoError(t,received.Recycle())}()
 value:=OldSized{Child:Sized{Tail:"old"}}
 require.NoError(t,value.UnmarshalParcel(received))
 defer func(){require.NoError(t,value.Child.Capture.Close())}()
 require.Equal(t,"old",value.Child.Tail);requirePipeUse(t,next)
}

func TestTruncatedJavaScalarsDoNotPublish(t *testing.T) {
 p:=parcel.New();defer func(){require.NoError(t,p.Recycle())}()
 p.WriteInt32(12);p.SetPosition(0)
 value:=Primitives{Head:13,Tail:17}
 require.Error(t,value.UnmarshalParcel(p))
 require.Equal(t,Primitives{Head:13,Tail:17},value)
}

func TestCreatorListOwnsOnlyAfterEnclosingPublication(t *testing.T) {
 for _,mode:=range []string{"deliver","late-rejection"} {t.Run(mode,func(t *testing.T){
  var sender [2]int
  require.NoError(t,unix.Pipe2(sender[:],unix.O_CLOEXEC|unix.O_NONBLOCK))
  defer unix.Close(sender[0]);defer unix.Close(sender[1])
  fd,err:=unix.FcntlInt(uintptr(sender[0]),unix.F_DUPFD_CLOEXEC,0);require.NoError(t,err)
  closed:=false
  defer func(){if !closed {_=unix.Close(fd)}}()
  preimage:=&ScreenCaptureResults{FenceFD:parcel.AbsentFileDescriptor}
  value:=CreatorList{Captures:[]*ScreenCaptureResults{preimage},Tail:17}
  wire:=parcel.New();defer wire.Recycle()
  wire.WriteInt32(1);wire.WriteInt32(1);writeCapture(wire,fd)
  if mode=="deliver" {wire.WriteInt32(41)}
  received:=parcel.FromReceivedBytes(wire.Data(),wire.Objects())
  err=value.UnmarshalParcel(received)
  if mode=="late-rejection" {
   require.Error(t,err);require.EqualValues(t,17,value.Tail);require.Len(t,value.Captures,1);require.Same(t,preimage,value.Captures[0])
   _,err=unix.FcntlInt(uintptr(fd),unix.F_GETFD,0);require.ErrorIs(t,err,unix.EBADF,"receipt closed before parcel recycle")
   closed=true;require.NoError(t,received.Recycle());requirePipeUse(t,sender);return
  }
  require.NoError(t,err);require.EqualValues(t,41,value.Tail);require.Len(t,value.Captures,1)
  require.NotSame(t,preimage,value.Captures[0]);require.EqualValues(t,fd,value.Captures[0].FenceFD)
  require.NoError(t,received.Recycle());requirePipeUse(t,[2]int{fd,sender[1]})
  require.NoError(t,value.Captures[0].Close());closed=true
  _,err=unix.FcntlInt(uintptr(fd),unix.F_GETFD,0);require.ErrorIs(t,err,unix.EBADF);requirePipeUse(t,sender)
 })}
}

func requirePipeUse(t *testing.T, pipe [2]int) {
 _,err:=unix.FcntlInt(uintptr(pipe[0]),unix.F_GETFD,0);require.NoError(t,err)
 _,err=unix.Write(pipe[1],[]byte{7});require.NoError(t,err)
 var data [1]byte;_,err=unix.Read(pipe[0],data[:]);require.NoError(t,err);require.Equal(t,byte(7),data[0])
}

func TestInlineReplacement(t *testing.T) {
 for _,kind:=range []string{"sized", "union", "java"} {
  for _,mode:=range []string{"success", "late-rejection"} {t.Run(kind+"/"+mode,func(t *testing.T){
   var old,next [2]int
   for _,p:=range []*[2]int{&old,&next}{require.NoError(t,unix.Pipe2(p[:],unix.O_CLOEXEC|unix.O_NONBLOCK));defer unix.Close(p[1])}
   preimage:=readOwnedCapture(t,old[0]);defer func(){require.NoError(t,preimage.Close())}()
   var chosen Choice;chosen.SetCapture(preimage)
   union:=UnionHolder{Choice:chosen,Tail:"old"}
   sized := Sized{Capture:preimage,Tail:"old"};java:=Java{Capture:preimage,Tail:"old"}
   wire:=parcel.New();defer func(){require.NoError(t,wire.Recycle())}()
   var end int
   if kind!="java" {end=parcel.WriteParcelableHeader(wire);wire.WriteInt32(1)}
   if kind=="union" {wire.WriteInt32(int32(ChoiceTagCapture));wire.WriteInt32(1)}
   writeCapture(wire,next[0])
   if mode=="success" {wire.WriteString16("new")} else {wire.WriteInt32(100)}
   if kind!="java" {parcel.WriteParcelableFooter(wire,end)}
   p:=parcel.FromReceivedBytes(wire.Data(),wire.Objects());defer func(){require.NoError(t,p.Recycle())}()
   var got ScreenCaptureResults;var err error;var tail string
   switch kind {
   case "sized": err=sized.UnmarshalParcel(p);got=sized.Capture;tail=sized.Tail
   case "java": err=java.UnmarshalParcel(p);got=java.Capture;tail=java.Tail
   case "union":
    err=union.UnmarshalParcel(p);tail=union.Tail
    var ok bool;got,ok=union.Choice.GetCapture();require.True(t,ok)
   }
   if mode=="late-rejection" {
    require.Error(t,err);require.EqualValues(t,old[0],got.FenceFD)
    require.Equal(t,"old",tail)
    _,fdErr:=unix.FcntlInt(uintptr(next[0]),unix.F_GETFD,0)
    if fdErr==nil{defer unix.Close(next[0])};require.ErrorIs(t,fdErr,unix.EBADF)
   } else {
    require.NoError(t,err);require.EqualValues(t,next[0],got.FenceFD)
    require.Equal(t,"new",tail)
    defer func(){require.NoError(t,got.Close())}();requirePipeUse(t,next)
   }
   requirePipeUse(t,old)
  })}
 }
}
`
