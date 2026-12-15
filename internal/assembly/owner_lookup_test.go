package assembly

import (
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"strings"
	"testing"
)

func lookupAPI() string {
	return strings.Replace(ops+readOp+writeOp+typedRoutes, "inbox: catalog.item.create.v1", "scope: platform\n    tenantFrom: {lookup: true, permission: catalog:delegate}", 1)
}
func TestLookupDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(tenantProject))
	if err != nil {
		t.Fatal(err)
	}
	data := lookupAPI()
	files, err := Render(p, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(files["api/http.gen.md"]), "target tenant from authorized object") {
		t.Fatal("missing owner lookup")
	}
	for _, pair := range [][2]string{{"scope: platform", ""}, {"id: body.key", "item: body.key"}, {"lookup: true", "lookup: false"}, {"lookup: true", "lookup: true, field: code"}, {"catalog:delegate", "catalog:create"}, {"catalog:delegate", "other:delegate"}, {"scope: platform", "scope: platform\n    challenge: true"}} {
		if _, err := Render(p, []byte(strings.Replace(data, pair[0], pair[1], 1))); err == nil {
			t.Fatal(pair)
		}
	}
	_, err = starter(operation{Name: "CreateItem", Action: "create", TenantFrom: &gen.TenantSelector{Lookup: true}}, "catalog")
	if err != nil {
		t.Fatal(err)
	}
}

func TestLookupCommand(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files[declaration] = tenantProject
	files[APIFile] = strings.Replace(lookupAPI(), "scope: platform", "scope: platform\n    invalidateLocal: true", 1)
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.NewReplacer(
		"type state struct{}", `type state struct{Invalidated []string}
 func(s *Service)invalidateCreateItem(tenant,id string){s.Invalidated=append(s.Invalidated,tenant+"/"+id)}`,
		"import(", "import (\n\"github.com/forgeplex/appkit/callctx\"\n\"github.com/forgeplex/appkit/tx\"\n",
		"func(*Service)AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", `var Owner string
 var Lookups int
 func(*Service)AuthorizeCreateItem(ctx context.Context,in CreateItemInput)(string,error){
 Lookups++
 if callctx.From(ctx).TenantID!=""||tx.HasTx(ctx)||tx.ReadsAllTenants(ctx)||in.ID=="foreign"{return "",context.Canceled}
 return Owner,nil}`,
		"type Writes interface{", "type Writes interface{Scope(context.Context)(string,error);",
		"func createItem(_ context.Context,_ CommandScope,in CreateItemInput)", "func createItem(ctx context.Context,w CommandScope,in CreateItemInput)",
		"return CreateItemOutput{in.ID,in.Title},nil", "scope,err:=w.Scope(ctx);return CreateItemOutput{in.ID,scope},err",
	).Replace(files[logic])
	files["internal/postgres/target.go"] = `package postgres
 import("context";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx")
 func(w *Writer)Scope(ctx context.Context)(string,error){
 var tenant string
 err:=w.db.QueryRow(ctx,"SELECT current_setting('app.tenant_id')").Scan(&tenant)
 actor,_:=appkit.ActorFrom(ctx)
 return actor.UserID+"/"+actor.TenantID+"/"+callctx.From(ctx).TenantID+"/"+tenant,err
 }`
	files["internal/module/owner_test.go"] = `package module
 import(
 "context";"net/http";"net/http/httptest";"os";"strings";"testing"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest/pgtest";"github.com/forgeplex/appkit/idem"
 "github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx";"github.com/forgeplex/appkit/pgtx"
 "example.org/catalog/internal/catalog";"example.org/catalog/internal/postgres";api "example.org/catalog/internal/http"
 )
 func actor(ctx context.Context,tenant string,perms ...string)context.Context{
 return appkit.WithActor(callctx.With(ctx,callctx.Meta{TenantID:tenant}),appkit.Actor{UserID:"user",TenantID:tenant,Perms:perms})
 }
 const base="catalog:create"
 const extra="catalog:delegate"
 func TestBeforeReplay(t *testing.T){
 svc:=&catalog.Service{}
 calls,writes:=0,0
 svc.BindWrites(func(context.Context,func(context.Context,catalog.Writes)error)error{writes++;return context.Canceled})
 ctx:=actor(t.Context(),"",base,extra)
 catalog.Lookups=0
 catalog.Owner="team"
 h:=api.NewCreateItemHandler(nil,svc,func(w http.ResponseWriter,r *http.Request,fields map[string]string,next http.Handler){
 calls++
 if fields["@owner"]!="team"||callctx.From(r.Context()).TenantID!=""{t.Fatal(fields)}
 if calls==1{w.WriteHeader(204);return}
 catalog.Owner="other"
 next.ServeHTTP(w,r)
 })
 request:=func(c context.Context,id string)int{
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/items?code=abc",strings.NewReader("{\"key\":\""+id+"\",\"title\":\"test\"}"))
 r.Header.Set("Content-Type","application/json");r.Header.Set(idem.HeaderKey,"abcd-efgh-1234-5678")
 w:=httptest.NewRecorder();h.ServeHTTP(w,r);return w.Code
 }
 for _,c:=range []context.Context{t.Context(),actor(ctx,"",base),actor(ctx,"",extra),actor(ctx,"tenant",base,extra),tx.WithReadAllTenants(ctx),tx.With(ctx,1)}{
 if request(c,"1")<400||catalog.Lookups!=0{t.Fatal("lookup before scope check")}
 }
 for _,bad:=range []string{""," bad","bad ","bad\x00key","00000000-0000-0000-0000-000000000000",string([]byte{0xff})}{
 catalog.Owner=bad
 if request(ctx,"1")!=403||calls!=0{t.Fatal("invalid target",bad)}
 }
 catalog.Owner="team"
 if request(ctx,"foreign")<400||calls!=0{t.Fatal("foreign object")}
 if request(ctx,"1")!=204||calls!=1{t.Fatal("authorized replay")}
 if request(ctx,"1")!=403||calls!=2||writes!=0||len(svc.Invalidated)!=0{t.Fatal("owner changed between replay and write")}
 }
 func TestScope(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"))
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pgtx.NewTenant(pool))
 c:=actor(ctx,"",base,extra)
 for _,owner:=range []string{"group","internal_group","a"}{
 catalog.Owner=owner
 out,err:=svc.CreateItem(c,catalog.CreateItemInput{ID:"1",Title:"test",Code:"abc"})
 if len(svc.Invalidated)!=1||svc.Invalidated[0]!=owner+"/1"{t.Fatal(owner,svc.Invalidated)}
 svc.Invalidated=nil
 if err!=nil||out.Title!="user//"+owner+"/"+owner||callctx.From(c).TenantID!=""{t.Fatal(owner,out,err)}
 }
 }`
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/module")
}
