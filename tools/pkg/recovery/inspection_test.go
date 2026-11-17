package recovery

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInspectionListsUnknownByteNamesAndPartialJournal preserves crash evidence without replay.
//
// Example: a truncated final frame is reported alongside opaque entries and original intent.
func TestInspectionListsUnknownByteNamesAndPartialJournal(t *testing.T) {
	t.Parallel()
	supported(t)
	root:=t.TempDir()
	c:=declareTest(t,root,nil)
	if err:=c.Stage([]byte("private payload"),0600); err!=nil { t.Fatal(err) }
	if err:=c.Close(); err!=nil { t.Fatal(err) }
	unknown:=string([]byte{'u',0xff})
	if err:=os.WriteFile(filepath.Join(c.Retained(),unknown),[]byte("opaque"),0600); err!=nil { t.Fatal(err) }
	f,err:=os.OpenFile(filepath.Join(c.Retained(),"journal"),os.O_APPEND|os.O_WRONLY,0)
	if err!=nil { t.Fatal(err) }
	if _,err:=f.Write([]byte("00000020 incomplete")); err!=nil { t.Fatal(err) }
	if err:=f.Close(); err!=nil { t.Fatal(err) }
	inspection,err:=Inspect(c.Retained())
	if err!=nil { t.Fatal(err) }
	if inspection.OriginalPath!=filepath.Join(root,"output.go") || len(inspection.Ambiguities)==0 { t.Fatalf("missing original path or ambiguity: %+v",inspection) }
	found:=false
	for _,entry:=range inspection.Entries { if entry.Name==unknown { found=true } }
	if !found { t.Fatal("unknown raw-byte name omitted") }
	data,err:=os.ReadFile(filepath.Join(c.Retained(),"staged"))
	if err!=nil || string(data)!="private payload" { t.Fatalf("inspection changed payload: %q %v",data,err) }
	if ok,err:=Recognize(c.Retained()); !ok || err!=nil { t.Fatalf("interrupted evidence lost protection: %v %v",ok,err) }
}

// TestInspectionReportsSlotMismatchWithoutRepair preserves unexpected object arrangements.
//
// Example: a durable successful Stage with its slot moved elsewhere remains ambiguous.
func TestInspectionReportsSlotMismatchWithoutRepair(t *testing.T) {
	t.Parallel()
	supported(t)
	c:=declareTest(t,t.TempDir(),nil)
	if err:=c.Stage([]byte("new"),0600); err!=nil { t.Fatal(err) }
	if err:=c.Close(); err!=nil { t.Fatal(err) }
	moved:=filepath.Join(c.Retained(),"unknown-slot")
	if err:=os.Rename(filepath.Join(c.Retained(),"staged"),moved); err!=nil { t.Fatal(err) }
	inspection,err:=Inspect(c.Retained())
	if err!=nil || len(inspection.Ambiguities)==0 { t.Fatalf("slot mismatch hidden: %+v %v",inspection,err) }
	data,err:=os.ReadFile(moved)
	if err!=nil || string(data)!="new" { t.Fatalf("unknown slot changed: %q %v",data,err) }
}

// TestRawDescriptorAndJournalPathsRoundTrip avoids Unicode normalization of output identity.
//
// Example: a generated basename containing invalid UTF-8 remains byte-exact in inspection.
func TestRawDescriptorAndJournalPathsRoundTrip(t *testing.T) {
	t.Parallel()
	supported(t)
	root:=t.TempDir()
	name:=string([]byte{'o',0xff,'.','g','o'})
	c,err:=Declare(root,Declaration{Producer:"aidl",Path:name,Action:Create},standaloneTest(t,root))
	if err!=nil { t.Fatal(err) }
	// Retain descriptor and stage artifacts while releasing only live handles.
	defer func(){ if err:=c.Close(); err!=nil { t.Error(err) } }()
	if err:=c.Stage([]byte("new"),0600); err!=nil { t.Fatal(err) }
	inspection,err:=Inspect(c.Retained())
	if err!=nil { t.Fatal(err) }
	if inspection.Declaration.Path!=name || inspection.OriginalPath!=filepath.Join(root,name) { t.Fatalf("path identity changed: %q %q",inspection.Declaration.Path,inspection.OriginalPath) }
	for _,record:=range inspection.Journal { if !bytes.Equal(record.Path,[]byte(name)) { t.Fatalf("journal path changed: %q",record.Path) } }
	if strings.Contains(inspection.OriginalPath,"\ufffd") { t.Fatal("invalid bytes replaced by Unicode text") }
}
