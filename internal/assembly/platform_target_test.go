package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func TestPlatformTargetDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(tenantProject))
	if err != nil {
		t.Fatal(err)
	}
	api := strings.Replace(tenantAPI(), "invalidateLocal: true", "scope: platform", 1)
	for _, format := range []string{"uuid", "tenant_key"} {
		files, err := Render(p, []byte(strings.Replace(api, "format: uuid", "format: "+format, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(files["api/http.gen.md"]), "catalog:delegate (required, target tenant from code)") {
			t.Fatal("missing mandatory delegation permission")
		}
	}
	for _, extra := range []string{"confirmation: approve_item", "challenge: true", "inbox: catalog.item.create.v1", selector} {
		if _, err = Render(p, []byte(strings.Replace(api, targetSelector, targetSelector+"\n    "+extra, 1))); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
}

func TestPlatformTargetCommand(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files[declaration] = tenantProject
	files[APIFile] = strings.Replace(tenantAPI(), "invalidateLocal: true", "scope: platform\n    invalidateLocal: true\n    snapshot: {selected: string}", 1)
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.NewReplacer(
		"type state struct{}", `type state struct{Invalidated []string}
 func(s *Service)invalidateCreateItem(tenant,id string){s.Invalidated=append(s.Invalidated,tenant+"/"+id)}`,
		"import(", "import (\n\"github.com/forgeplex/appkit/callctx\"\n\"github.com/forgeplex/appkit/tx\"\n",
		"func(*Service)AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", `func(*Service)AuthorizeCreateItem(ctx context.Context,in CreateItemInput)error{
 if callctx.From(ctx).TenantID!=""||in.ID=="foreign"{return context.Canceled};return nil}`,
		"type Writes interface{", "type Writes interface{Scope(context.Context)(string,error);",
		"func createItem(_ context.Context,_ CommandScope,in CreateItemInput)", "func createItem(ctx context.Context,w CommandScope,in CreateItemInput,snap createItemSnapshot)",
		"return CreateItemOutput{in.ID,in.Title},nil", `if snap.Selected!=in.Code || !tx.HasTx(ctx){return CreateItemOutput{},context.Canceled}
 scope,err:=w.Scope(ctx);return CreateItemOutput{in.ID,scope},err`,
	).Replace(files[logic])
	files[logic] += `
 var Loads int
 func(*Service)loadCreateItemSnapshot(ctx context.Context,in CreateItemInput)(createItemSnapshot,error){
 Loads++
 actor,_:=appkit.ActorFrom(ctx)
 if actor.UserID!="user"||actor.TenantID!=""||callctx.From(ctx).TenantID!=""||tx.HasTx(ctx)||tx.ReadsAllTenants(ctx)||in.ID=="fail"{return createItemSnapshot{},context.Canceled}
 selected:=in.Code
 in.Code=""
 return createItemSnapshot{Selected:selected},nil
 }`
	files["internal/postgres/target.go"] = `package postgres
 import("context";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx")
 func(w *Writer)Scope(ctx context.Context)(string,error){
 var tenant string
 err:=w.db.QueryRow(ctx,"SELECT current_setting('app.tenant_id')").Scan(&tenant)
 actor,_:=appkit.ActorFrom(ctx)
 return actor.UserID+"/"+actor.TenantID+"/"+callctx.From(ctx).TenantID+"/"+tenant,err
 }`
	files["internal/module/target_test.go"] = `package module
 import(
 "context";"net/http";"net/http/httptest";"os";"strings";"testing"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest/pgtest";"github.com/forgeplex/appkit/idem"
 "github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx";"github.com/forgeplex/appkit/pgtx"
 "example.org/catalog/internal/catalog";"example.org/catalog/internal/postgres";api "example.org/catalog/internal/http"
 )
 const base="catalog:create"
 const extra="catalog:delegate"
 const target="22222222-2222-4222-8222-222222222222"
 func actor(ctx context.Context,tenant string,perms ...string)context.Context{
 return appkit.WithActor(callctx.With(ctx,callctx.Meta{TenantID:tenant}),appkit.Actor{UserID:"user",TenantID:tenant,Perms:perms})
 }
 func TestBeforeReplay(t *testing.T){
 catalog.Loads=0
 svc:=&catalog.Service{}
 writes,replays:=0,0
 svc.BindWrites(func(context.Context,func(context.Context,catalog.Writes)error)error{writes++;return nil})
 ctx:=actor(t.Context(),"",base,extra)
 h:=api.NewCreateItemHandler(nil,svc,func(w http.ResponseWriter,r *http.Request,_ map[string]string,_ http.Handler){
 if callctx.From(r.Context()).TenantID!=""{t.Fatal("changed caller before replay")}
 replays++;w.WriteHeader(204)})
 request:=func(c context.Context,id,owner string)int{
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/items",strings.NewReader("{\"key\":\""+id+"\",\"title\":\"test\",\"owner\":\""+owner+"\"}"))
 r.Header.Set("Content-Type","application/json");r.Header.Set(idem.HeaderKey,"abcd-efgh-1234-5678")
 w:=httptest.NewRecorder();h.ServeHTTP(w,r);return w.Code
 }
 if request(ctx,"1",target)!=204||replays!=1||len(svc.Invalidated)!=0{t.Fatal("expected authorized replay")}
 reject:=func(c context.Context,id,owner string){
 if _,e:=svc.CreateItem(c,catalog.CreateItemInput{ID:id,Title:"test",Code:owner});e==nil||writes!=0{t.Fatal("unexpected write")}
 if request(c,id,owner)<400||replays!=1||writes!=0{t.Fatal("unexpected replay")}
 }
 for _,c:=range []context.Context{t.Context(),actor(ctx,"",base),actor(ctx,"",extra),actor(ctx,target,base,extra),callctx.With(ctx,callctx.Meta{TenantID:target}),tx.WithReadAllTenants(ctx),tx.With(ctx,1)}{reject(c,"1",target)}
 for _,bad:=range []string{"","invalid","00000000-0000-0000-0000-000000000000"}{reject(ctx,"1",bad)}
 reject(ctx,"foreign",target)
 if catalog.Loads!=0{t.Fatal("snapshot before authorization or on replay")}
 if _,err:=svc.CreateItem(ctx,catalog.CreateItemInput{ID:"fail",Title:"test",Code:target});err==nil||writes!=0||catalog.Loads!=1{t.Fatal("snapshot failure must prevent writes")}
 }
 func TestScope(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"))
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pgtx.NewTenant(pool))
 c:=actor(ctx,"",base,extra)
 for _,owner:=range []string{target,"33333333-3333-4333-8333-333333333333",target}{
 out,err:=svc.CreateItem(c,catalog.CreateItemInput{ID:"1",Title:"test",Code:owner})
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
