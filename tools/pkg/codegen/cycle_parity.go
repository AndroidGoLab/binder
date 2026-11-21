package codegen

import (
 "bytes"
 "fmt"
 "go/ast"
 "go/format"
 goparser "go/parser"
 "go/token"
 "path"
 "strconv"
 "strings"
)

// cycleParityShape normalizes import aliases and isolates modeled blocked slots.
//
// Example: netTypes.Uri and types.Uri normalize alike when their imports match.
func cycleParityShape(src []byte, blocked map[string]string, split bool) (string, error) {
 fs := token.NewFileSet()
 f, err := goparser.ParseFile(fs,"",src,0)
 if err != nil { return "",err }
 aliases:=map[string]string{}
 for _,i:=range f.Imports { p,_:=strconv.Unquote(i.Path.Value); a:=path.Base(p); if i.Name!=nil {a=i.Name.Name}; aliases[a]=strings.TrimSuffix(p,"/types") }
 var result strings.Builder
 render:=func(n ast.Node) string { var b bytes.Buffer; _=format.Node(&b,fs,n); return b.String() }
 for _,d:=range f.Decls {
  switch v:=d.(type) {
  case *ast.GenDecl:
   if v.Tok==token.IMPORT { continue }
   for _,s:=range v.Specs { if t,ok:=s.(*ast.TypeSpec);ok { if st,ok:=t.Type.(*ast.StructType);ok { fields:=st.Fields.List[:0]; for _,field:=range st.Fields.List { if len(field.Names)==1 && blocked[field.Names[0].Name]!="" {continue};fields=append(fields,field) };st.Fields.List=fields } } }
  case *ast.FuncDecl:
   if len(blocked)!=0 && (v.Name.Name=="MarshalParcel"||v.Name.Name=="UnmarshalParcel") && v.Body!=nil {
    for i,st:=range v.Body.List { txt:=render(st); for field,guard:=range blocked {
      if split { if !strings.Contains(txt,strconv.Quote(guard+": %w")) || !strings.Contains(txt,"parcel.ErrIncompleteCodec") {continue} } else { found:=false;ast.Inspect(st,func(n ast.Node)bool{if s,ok:=n.(*ast.SelectorExpr);ok && s.Sel.Name==field {if x,ok:=s.X.(*ast.Ident);ok&&x.Name=="s"{found=true}};return !found});if !found{continue} }
      v.Body.List[i]=&ast.ExprStmt{X:&ast.CallExpr{Fun:ast.NewIdent("blocked"+field)}};break
    } }
   }
  }
  ast.Inspect(d,func(n ast.Node) bool { if s,ok:=n.(*ast.SelectorExpr);ok { if x,ok:=s.X.(*ast.Ident);ok && aliases[x.Name]!="" && x.Obj==nil {x.Name=aliases[x.Name]} };return true })
  result.WriteString(render(d));result.WriteByte('\n')
 }
 return result.String(),nil
}

// verifyCycleParity rejects unexplained declaration or wire-body differences.
//
// Example: a skipped delegate without the matching guard fails generation.
func verifyCycleParity(canonical, copy []byte, blocked map[string]string) error {
 a,err:=cycleParityShape(canonical,blocked,false);if err!=nil{return err}
 b,err:=cycleParityShape(copy,blocked,true);if err!=nil{return err}
 if a!=b{return fmt.Errorf("split declaration or codec differs from canonical emission")};return nil
}
