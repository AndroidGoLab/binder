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

func TestEmittedFDAggregateOwnership(t *testing.T) {
	fd := &parser.TypeSpecifier{Name: "FileDescriptor"}
	decl := &parser.ParcelableDecl{ParcName: "Aggregate", Fields: []*parser.FieldDecl{
		{FieldName: "byName", Type: &parser.TypeSpecifier{Name: "Map", TypeArgs: []*parser.TypeSpecifier{{Name: "String"}, fd}}},
		{FieldName: "tail", Type: &parser.TypeSpecifier{Name: "int"}},
	}}
	src, err := GenerateParcelable(decl, "example", "example.Aggregate")
	require.NoError(t, err)
	d := t.TempDir()
	fixture := filepath.Join(d, "aggregate.go")
	witness := filepath.Join(d, "aggregate_test.go")
	require.NoError(t, os.WriteFile(fixture, src, 0600))
	require.NoError(t, os.WriteFile(witness, []byte(fdAggregateWitness), 0600))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-p=2", "-count=1", "-v", fixture, witness)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

const fdAggregateWitness = `//go:build linux

package example

import (
 "testing"

 "github.com/AndroidGoLab/binder/parcel"
 "github.com/stretchr/testify/require"
 "golang.org/x/sys/unix"
)

func TestGeneratedMapOwnsOnlyLastValueAndRollsBackOnFailure(t *testing.T) {
 for _, caseName := range []string{"success", "late-failure"} {
  t.Run(caseName,func(t *testing.T){
   var first, last [2]int
   require.NoError(t,unix.Pipe(first[:]));require.NoError(t,unix.Pipe(last[:]))
   defer unix.Close(first[0]);defer unix.Close(last[0])
   p:=parcel.New();defer p.Recycle()
   end:=parcel.WriteParcelableHeader(p)
   p.WriteInt32(2)
   p.WriteString16("key");p.WriteFileDescriptor(int32(first[1]))
   p.WriteString16("key");p.WriteFileDescriptor(int32(last[1]))
   if caseName=="success" { p.WriteInt32(900) } else { p.WriteRawBytes([]byte{1,2}) }
   parcel.WriteParcelableFooter(p,end)
   input:=parcel.FromReceivedBytes(p.Data(),p.Objects()); defer input.Recycle()
   if caseName=="late-failure" { input.SetReadLimit(input.Len()-2) }
   receiver:=Aggregate{ByName:map[string]int32{"old":99},Tail:5}
   err:=receiver.UnmarshalParcel(input)
   _,firstErr:=unix.FcntlInt(uintptr(first[1]),unix.F_GETFD,0)
   require.ErrorIs(t,firstErr,unix.EBADF)
   _,lastErr:=unix.FcntlInt(uintptr(last[1]),unix.F_GETFD,0)
   if caseName=="success" {
    require.NoError(t,err);require.Equal(t,map[string]int32{"key":int32(last[1])},receiver.ByName)
    require.EqualValues(t,900,receiver.Tail);require.NoError(t,lastErr)
    defer unix.Close(last[1])
    _,err=unix.Write(last[1],[]byte{7});require.NoError(t,err)
   } else {
    require.Error(t,err);require.Equal(t,map[string]int32{"old":99},receiver.ByName);require.EqualValues(t,5,receiver.Tail)
    require.ErrorIs(t,lastErr,unix.EBADF)
   }
  })
 }
}
`
