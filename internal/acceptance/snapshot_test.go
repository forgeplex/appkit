package acceptance

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	appfiles "github.com/forgeplex/appkit/internal/workspace"
)

func TestCommandSnapshot(t *testing.T) {
	w := newWorkspace(t)
	dir := w.project(t, "catalog", false, true)
	spec := strings.Replace(createItem, "inbox: catalog.item.create.v1", "snapshot: {head_seq: int64}", 1)
	write(t, filepath.Join(dir, assembly.APIFile), []byte("version: 1\noperations:\n"+spec))
	plan, err := assembly.PlanAdd(t.Context(), dir, "CreateItem")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appfiles.Apply(t.Context(), dir, plan); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "internal/catalog/usecase_createitem")
	if !bytes.Contains(read(t, base+".go"), []byte("loadCreateItemSnapshot")) {
		t.Fatal("missing snapshot starter")
	}
	w.goOK(t, dir, nil, "mod", "tidy")
	w.goOK(t, dir, nil, "build", "-mod=readonly", "./...")
	for _, path := range []string{"contract/api/service.gen.go", "contract/api/openapi.yaml", "internal/http/op_createitem.gen.go"} {
		data := read(t, filepath.Join(dir, path))
		if bytes.Contains(data, []byte("HeadSeq")) || bytes.Contains(data, []byte("head_seq")) {
			t.Fatal("server field exposed", path)
		}
	}
	write(t, base+".go", []byte(`package catalog
import("context";"errors";"strconv")
func(*Service)AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}
type probe struct{reads,writes int;fail bool}
type probeKey struct{}
func(*Service)loadCreateItemSnapshot(ctx context.Context)(createItemSnapshot,error){
 p:=ctx.Value(probeKey{}).(*probe)
 p.reads++
 if p.fail||p.writes!=0{return createItemSnapshot{},errors.New("snapshot unavailable")}
 return createItemSnapshot{HeadSeq:42},nil
}
func createItem(_ context.Context,_ CommandScope,in CreateItemInput,snap createItemSnapshot)(CreateItemOutput,error){
 return CreateItemOutput{ID:in.ID,Title:strconv.FormatInt(snap.HeadSeq,10)},nil
}
`))
	write(t, base+"_test.go", []byte(`package catalog
import("context";"testing";"github.com/forgeplex/appkit/tx")
func TestCreateItem(t *testing.T){
 p:=new(probe)
 svc:=NewService(Dependencies{},nil,func(ctx context.Context,fn func(context.Context,Writes)error)error{
  if p.reads!=1{t.Fatal("snapshot must precede transaction")}
  p.writes++
  return fn(ctx,nil)
 })
 ctx:=context.WithValue(t.Context(),probeKey{},p)
 in:=CreateItemInput{ID:"a",Title:"title",Code:"ok"}
 if _,err:=svc.CreateItem(ctx,CreateItemInput{});err==nil||p.reads!=0||p.writes!=0{t.Fatal("invalid input")}
 if _,err:=svc.CreateItem(tx.With(ctx,1),in);err==nil||p.reads!=0||p.writes!=0{t.Fatal("inherited transaction")}
 p.fail=true
 if _,err:=svc.CreateItem(ctx,in);err==nil||p.reads!=1||p.writes!=0{t.Fatal("failed read")}
 *p=probe{}
 out,err:=svc.CreateItem(ctx,in)
 if err!=nil||p.reads!=1||p.writes!=1||out.Title!="42"{t.Fatal(out,err,p)}
}
`))
	w.validate(t, dir)
}
