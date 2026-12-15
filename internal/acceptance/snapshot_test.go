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
	spec = strings.Replace(spec, "code: query.code}", "code: query.code, memo: body.memo, lines: body.lines}", 1)
	spec += "    rules:\n      memo: {optional: true}\n      lines: {max_items: 4, items: {fields: {names: {max_items: 4, items: {}}, note: {optional: true}}}}\n"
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
func checkCopy(in CreateItemInput)error{
 if in.Memo==nil||*in.Memo!="m"||len(in.Lines)!=1||in.Lines[0].Note==nil||*in.Lines[0].Note!="n"||len(in.Lines[0].Names)!=1||in.Lines[0].Names[0]!="first"{return errors.New("input changed")}
 return nil
}
func mutate(in CreateItemInput){*in.Memo="x";*in.Lines[0].Note="x";in.Lines[0].Names[0]="x";in.Lines[0].Names=nil}
func(*Service)AuthorizeCreateItem(ctx context.Context,in CreateItemInput)error{
 p:=ctx.Value(probeKey{}).(*probe)
 p.auth++
 if p.deny{return errors.New("denied")}
 if err:=checkCopy(in);err!=nil{return err}
 mutate(in)
 return nil
}
type probe struct{auth,reads,writes int;fail,deny,http bool}
type probeKey struct{}
func WithHTTPProbe(ctx context.Context)(context.Context,func()(int,int)){
 p:=&probe{http:true}
 return context.WithValue(ctx,probeKey{},p),func()(int,int){return p.auth,p.reads}
}
func(*Service)loadCreateItemSnapshot(ctx context.Context,in CreateItemInput)(createItemSnapshot,error){
 p:=ctx.Value(probeKey{}).(*probe)
 p.reads++
 if (!p.http&&p.auth!=1)||(p.http&&p.auth!=2)||in.ID!="a"||checkCopy(in)!=nil{return createItemSnapshot{},errors.New("snapshot order or input")}
 mutate(in)
 if p.fail||p.writes!=0{return createItemSnapshot{},errors.New("snapshot unavailable")}
 return createItemSnapshot{HeadSeq:42},nil
}
func createItem(_ context.Context,_ CommandScope,in CreateItemInput,snap createItemSnapshot)(CreateItemOutput,error){
 if err:=checkCopy(in);err!=nil{return CreateItemOutput{},err}
 return CreateItemOutput{ID:in.ID,Title:strconv.FormatInt(snap.HeadSeq,10)},nil
}
`))
	write(t, base+"_test.go", []byte(`package catalog
import("context";"encoding/json";"testing";"github.com/forgeplex/appkit/apperr";"github.com/forgeplex/appkit/tx")
func TestCreateItem(t *testing.T){
 p:=new(probe)
 svc:=NewService(Dependencies{},nil,func(ctx context.Context,fn func(context.Context,Writes)error)error{
  if p.reads!=1{t.Fatal("snapshot must precede transaction")}
  p.writes++
  return fn(ctx,nil)
 })
 ctx:=context.WithValue(t.Context(),probeKey{},p)
 var in CreateItemInput
 if err:=json.Unmarshal([]byte("{\"ID\":\"a\",\"Title\":\"title\",\"Code\":\"ok\",\"Memo\":\"m\",\"Lines\":[{\"note\":\"n\",\"names\":[\"first\"]}]}"),&in);err!=nil{t.Fatal(err)}
 unbound:=new(Service)
 if out,err:=unbound.CreateItem(ctx,in);!apperr.Is(err,apperr.CodeUnavailable)||out.Title!=""||p.reads!=0||p.writes!=0{t.Fatal("unbound snapshot",out,err,p)}
 if _,err:=svc.CreateItem(ctx,CreateItemInput{});err==nil||p.reads!=0||p.writes!=0{t.Fatal("invalid input")}
 if _,err:=svc.CreateItem(tx.With(ctx,1),in);err==nil||p.reads!=0||p.writes!=0{t.Fatal("inherited transaction")}
 if p.auth!=0{t.Fatal("authorization before validation or boundary")}
 p.deny=true
 if _,err:=svc.CreateItem(ctx,in);err==nil||p.auth!=1||p.reads!=0||p.writes!=0{t.Fatal("authorization must precede snapshot")}
 *p=probe{fail:true}
 if _,err:=svc.CreateItem(ctx,in);err==nil||p.reads!=1||p.writes!=0{t.Fatal("failed read")}
 *p=probe{}
 out,err:=svc.CreateItem(ctx,in)
 if err!=nil||p.reads!=1||p.writes!=1||out.Title!="42"||checkCopy(in)!=nil{t.Fatal(out,err,p)}
}
`))
	write(t, filepath.Join(dir, "internal/http/snapshot_test.go"), []byte(`package http
import (
 "context"
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"
 "example.test/catalog/internal/catalog"
 "github.com/forgeplex/appkit/idem"
)
func TestHTTPInputIsolation(t *testing.T){
 writes:=0
 svc:=catalog.NewService(catalog.Dependencies{},nil,func(ctx context.Context,fn func(context.Context,catalog.Writes)error)error{
  writes++
  return fn(ctx,nil)
 })
 replayed:=false
 h:=NewCreateItemHandler(nil,svc,func(w http.ResponseWriter,r *http.Request,fields map[string]string,next http.Handler){
  if replayed{w.WriteHeader(200);return}
  replayed=true
  next.ServeHTTP(w,r)
 })
 for _,want:=range []int{201,200}{
  ctx,counts:=catalog.WithHTTPProbe(t.Context())
  req:=httptest.NewRequestWithContext(ctx,"POST","/catalog/v1/items?code=ok",strings.NewReader(`+"\x60"+`{"key":"a","title":"title","memo":"m","lines":[{"note":"n","names":["first"]}]}`+"\x60"+`))
  req.Header.Set("Content-Type","application/json")
  req.Header.Set(idem.HeaderKey,"request-1")
  rec:=httptest.NewRecorder()
  h.ServeHTTP(rec,req)
  auth,reads:=counts()
  if want==201&&(auth!=2||reads!=1)||want==200&&(auth!=1||reads!=0){t.Fatal("authorization and snapshot order",auth,reads)}
  if rec.Code!=want||writes!=1{t.Fatal(rec.Code,rec.Body,writes)}
 }
}
`))
	w.validate(t, dir)
}
