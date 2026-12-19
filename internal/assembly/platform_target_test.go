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
	const confirmation = "confirmation: approve_item"
	for _, rejected := range []string{
		strings.Replace(api, "scope: platform", confirmation, 1),
		strings.Replace(lookupAPI(), "scope: platform", "scope: platform\n    "+confirmation, 1),
	} {
		if _, err = Render(p, []byte(rejected)); err == nil {
			t.Fatal("confirmation requires an explicit platform target")
		}
	}
	for _, extra := range []string{"challenge: true", "inbox: catalog.item.create.v1", selector} {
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

func TestGuardedPlatformDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(tenantProject))
	if err != nil {
		t.Fatal(err)
	}
	const protected = "scope: platform\n    confirmation: approve_item\n    guarded: true"
	valid := strings.Replace(tenantAPI(), "invalidateLocal: true", protected, 1)
	if _, err := Render(p, []byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(valid, "confirmation: approve_item", "", 1),
		strings.Replace(valid, "scope: platform", "", 1),
		strings.Replace(valid, targetSelector, "", 1),
		strings.Replace(valid, protected, protected+"\n    snapshot: {value: string}", 1),
		strings.Replace(valid, protected, protected+"\n    invalidateLocal: true", 1),
	} {
		if _, err := Render(p, []byte(bad)); err == nil {
			t.Fatal("accepted incompatible command guard")
		}
	}
}

func TestConfirmedPlatformTarget(t *testing.T) {
	testConfirmedPlatformTarget(t, false)
}
func TestGuardedPlatformTarget(t *testing.T) {
	testConfirmedPlatformTarget(t, true)
}
func testConfirmedPlatformTarget(t *testing.T, guarded bool) {
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files[declaration] = tenantProject
	files[APIFile] = strings.Replace(tenantAPI(), "invalidateLocal: true", "scope: platform\n    confirmation: approve_item", 1)
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.NewReplacer(
		"type Writes interface{", "type Writes interface{Owner(context.Context)(string,error);",
		"func createItem(_ context.Context,_ CommandScope,in CreateItemInput)", "func createItem(ctx context.Context,w CommandScope,in CreateItemInput)",
		"return CreateItemOutput{in.ID,in.Title},nil", "owner,err:=w.Owner(ctx);return CreateItemOutput{in.ID,owner},err",
	).Replace(files[logic])
	files["internal/postgres/owner.go"] = `package postgres
 import "context"
 func(w *Writer)Owner(ctx context.Context)(string,error){
 var owner string
 err:=w.db.QueryRow(ctx,"SELECT current_setting('app.tenant_id')").Scan(&owner)
 return owner,err
 }`
	files["internal/module/confirmation_test.go"] = `package module
 import(
 "context";"net/http";"net/http/httptest";"os";"strings";"testing";"log/slog"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest";"github.com/forgeplex/appkit/apperr"
 "github.com/forgeplex/appkit/apptest/pgtest";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/pgtx"
 "example.org/catalog/internal/catalog";"example.org/catalog/internal/postgres";api "example.org/catalog/internal/http"
 )
 func TestApprovedTarget(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"))
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pgtx.NewTenant(pool))
 const owner="22222222-2222-4222-8222-222222222222"
 const other="33333333-3333-4333-8333-333333333333"
 const body="{\"key\":\"1\",\"title\":\"test\",\"owner\":\""+owner+"\"}"
 actor:=appkit.Actor{UserID:"admin",Perms:[]string{"catalog:create","catalog:delegate"}}
 ctx=appkit.WithActor(ctx,actor)
 if _,e:=svc.CreateItem(ctx,catalog.CreateItemInput{ID:"1",Title:"test",Code:owner});e==nil{t.Fatal("direct invocation")}
 calls,replays:=0,0
 confirm:=apptest.UserConfirmation(t,"catalog.CreateItem","platform",func(c context.Context,req appkit.ConfirmationRequest)error{
 calls++
 if callctx.From(c).TenantID!=""{t.Fatal("confirmation in tenant scope")}
 if string(req.Body)!=body||req.ID!="confirmed"{return apperr.PermissionDenied("unapproved request")}
 return nil
 })
 h:=api.NewCreateItemHandler(slog.Default(),svc,func(w http.ResponseWriter,r *http.Request,_ map[string]string,next http.Handler){
 replays++
 if replays==2{w.WriteHeader(202);return}
 next.ServeHTTP(w,r)
 },confirm)
 request:=func(c context.Context,target,proof string)int{
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/items",strings.NewReader(strings.Replace(body,owner,target,1)))
 r.Header.Set("Content-Type","application/json")
 r.Header.Set("Idempotency-Key","abcd-efgh-1234-5678")
 r.Header.Set("X-Action-Auth-ID",proof)
 w:=httptest.NewRecorder();h.ServeHTTP(w,r)
 if w.Code==201&&!strings.Contains(w.Body.String(),owner){t.Fatal("wrong database tenant",w.Body.String())}
 return w.Code
 }
 actor.Perms=[]string{"catalog:create"}
 if request(appkit.WithActor(ctx,actor),owner,"confirmed")!=403||request(ctx,owner,"")!=403||calls!=0{t.Fatal("missing permission or proof")}
 if request(ctx,other,"confirmed")!=403||replays!=0{t.Fatal("changed target reached replay")}
 if code:=request(ctx,owner,"confirmed");code!=201{t.Fatal("write",code)}
 if request(ctx,owner,"invalid")!=403||replays!=1{t.Fatal("unapproved replay")}
 if request(ctx,owner,"confirmed")!=202||replays!=2||calls!=4{t.Fatal("approved replay")}
 }`
	if guarded {
		files[APIFile] = strings.Replace(files[APIFile], "scope: platform", "scope: platform\n    guarded: true", 1)
		files[logic] += `
 var GuardCalls int
 var RunGuard func(context.Context,CreateItemInput,func()error)error
 func(s *Service)guardCreateItem(ctx context.Context,in CreateItemInput,apply func()error)error{
 GuardCalls++
 return RunGuard(ctx,in,apply)
 }`
		const writer = "internal/postgres/owner.go"
		files[writer] = strings.NewReplacer(
			"func(w *Writer)Owner", `var CommandXID string
 var FailWrite bool
 func(w *Writer)Owner`,
			`current_setting('app.tenant_id')").Scan(&owner)`, `current_setting('app.tenant_id'),pg_current_xact_id()::text").Scan(&owner,&CommandXID)
 if err==nil&&FailWrite{return "",context.Canceled}`,
		).Replace(files[writer])
		const test = "internal/module/confirmation_test.go"
		files[test] = strings.NewReplacer(
			"if code:=request(ctx,owner", `if catalog.GuardCalls!=0{t.Fatal("guard before confirmation")}
 checkResult:=func(want string){
 var state string
 if e:=pool.QueryRow(ctx,"SELECT pg_xact_status($1::text::xid8)",postgres.CommandXID).Scan(&state);e!=nil||state!=want{t.Fatal("transaction state before guard returned",e,state)}
 }
 var late func() error
 catalog.RunGuard=func(c context.Context,in catalog.CreateItemInput,apply func()error)error{
 if callctx.From(c).TenantID!=""||in.Code!=owner{t.Fatal("wrong guard scope")}
 late=apply
 if err:=apply();err!=nil{return err}
 checkResult("committed")
 if apply()==nil{t.Fatal("repeated write")}
 return nil
 }
 if code:=request(ctx,owner`,
			`t.Fatal("approved replay")}`, `t.Fatal("approved replay")}
 if catalog.GuardCalls!=1||late()==nil{t.Fatal("guard replay or escaped callback")}
 catalog.RunGuard=func(_ context.Context,_ catalog.CreateItemInput,apply func()error)error{late=apply;return nil}
 if request(ctx,owner,"confirmed")!=503||late()==nil{t.Fatal("missing guard execution")}
 catalog.RunGuard=func(_ context.Context,_ catalog.CreateItemInput,_ func()error)error{return apperr.PermissionDenied("disabled")}
 if request(ctx,owner,"confirmed")!=403{t.Fatal("guard denial")}
 postgres.FailWrite=true
 catalog.RunGuard=func(_ context.Context,_ catalog.CreateItemInput,apply func()error)error{
 if apply()==nil{t.Fatal("write should fail")}
 checkResult("aborted")
 return nil
 }
 if code:=request(ctx,owner,"confirmed");code>=200&&code<300{t.Fatal("masked write failure")}`,
		).Replace(files[test])
	}
	testConfirmedProgram(t, files, "platform")
}
