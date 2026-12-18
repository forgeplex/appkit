package assembly

import (
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/outbox"
	"os"
	"strings"
	"testing"
)

const batchProject = tenantProject + "tenantBatch: true\n"
const batchDeclaration = "tenantBatch: {permission: catalog:distribute}"

func batchAPI() string {
	return ops + readOp + strings.Replace(writeOp, "inbox: catalog.item.create.v1", batchDeclaration, 1) + typedRoutes
}

func TestBatchCommandDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(batchProject))
	if err != nil {
		t.Fatal(err)
	}
	render := func(api string) error { _, err := Render(p, []byte(api)); return err }
	if err = render(batchAPI()); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"challenge: true", "invalidateLocal: true", "scope: unknown", targetSelector, selector, "inbox: catalog.item.create.v1"} {
		if render(strings.Replace(batchAPI(), batchDeclaration, batchDeclaration+"\n    "+other, 1)) == nil {
			t.Error("accepted", other)
		}
	}
	for _, perm := range []string{"", "catalog:create", "foreign:distribute"} {
		if render(strings.Replace(batchAPI(), "catalog:distribute", perm, 1)) == nil {
			t.Error("accepted", perm)
		}
	}
	for _, bad := range []string{strings.Replace(batchAPI(), "permission: catalog:create", "public: true", 1), strings.Replace(batchAPI(), "permission: catalog:read", batchDeclaration+"\n    permission: catalog:read", 1)} {
		if render(bad) == nil {
			t.Error("accepted public operation or query")
		}
	}
	m, err := resolve(p, []byte(batchAPI()))
	if err != nil {
		t.Fatal(err)
	}
	const prefix = `package postgres
 import q "example.org/catalog/internal/postgres/sqlc"
 `
	const rel = "internal/postgres/queries.go"
	const valid = "func(w *BatchWriter)save(){q.New(w.db)}"
	if v := inspectSource(m, rel, []byte(prefix+valid)); len(v) != 0 {
		t.Fatal(v)
	}
	for _, invalid := range []string{"func(w *BatchWriter)save(){if w:=other();w!=nil{q.New(w.db)}}", "func(w *Store)save(){q.New(w.db)}"} {
		if len(inspectSource(m, rel, []byte(prefix+invalid))) == 0 {
			t.Error(invalid)
		}
	}
	plain, err := resolve(p, []byte(ops+readOp+writeOp+typedRoutes))
	if err != nil {
		t.Fatal(err)
	}
	if len(inspectSource(plain, rel, []byte(prefix+valid))) == 0 {
		t.Fatal("batch writer accepted without batch command")
	}
	p.TenantBatch = false
	if render(batchAPI()) == nil {
		t.Fatal("missing project approval")
	}
}

func batchFiles(t *testing.T) map[string]string {
	t.Helper()
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files[declaration] = batchProject
	files[APIFile] = batchAPI()
	files["db/migrations/0002_events.sql"] = outbox.MigrationSQL("catalog")
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.Split(files[logic], "func createItem(")[0] + `
 type BatchWrites interface {
 WithinTenant(context.Context,string,func(context.Context,BatchWrites)error)error
 Record(context.Context)error
 Publish(context.Context,appkit.Event)error
 }
 func createItem(ctx context.Context,w BatchScope,in CreateItemInput)(CreateItemOutput,error){
 err:=w.WithinTenant(ctx,"one",func(tc context.Context,first BatchWrites)error{
 if err:=first.Record(tc);err!=nil{return err}
 if err:=first.Publish(tc,appkit.Event{Topic:"catalog.item.created.v1"});err!=nil{return err}
 switch in.ID{
 case "denied":
 return first.WithinTenant(tc,"blocked",func(context.Context,BatchWrites)error{return nil})
 case "unauthorized":
 _=first.WithinTenant(tc,"blocked",func(context.Context,BatchWrites)error{return nil})
 return nil
 case "wrong":
 _=first.Record(ctx)
 return nil
 }
 return first.WithinTenant(tc,"two",func(tc context.Context,second BatchWrites)error{
 if err:=second.Record(tc);err!=nil{return err}
 if in.ID=="rollback"{return context.Canceled}
 return second.Publish(tc,appkit.Event{Topic:"catalog.item.created.v1"})
 })
 })
 return CreateItemOutput{ID:in.ID,Title:in.Title},err
 }
 `
	files["internal/postgres/record.go"] = `package postgres
 import("context";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx")
 func authorizeTenantWrite(ctx context.Context,id string)error{
 if tx.ReadsAllTenants(ctx)&&id=="one"||callctx.From(ctx).TenantID=="one"&&id=="two"{return nil}
 return context.Canceled
 }
 func(w *BatchWriter)Record(ctx context.Context)error{
 _,err:=w.db.Exec(ctx,"INSERT INTO catalog.seen VALUES(current_setting('app.tenant_id'),pg_current_xact_id()::text)")
 return err
 }`
	return files
}

func runBatchFixture(t *testing.T, files map[string]string, path string, platform bool) {
	t.Helper()
	if platform {
		files[APIFile] = strings.Replace(files[APIFile], batchDeclaration, batchDeclaration+"\n    scope: platform", 1)
		files[path] = strings.NewReplacer(`"owner"`, `""`, `"approve_batch","tenant"`, `"approve_batch","platform"`, "appkit.ConfirmCommands(", "appkit.ConfirmPlatformCommands(").Replace(files[path])
	}
	dir := t.TempDir()
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	log := run(t, dir, "test", "-v", "-mod=mod", "-count=1", "./internal/module")
	pgCase := "TestScope"
	if strings.Contains(path, "confirmation") {
		pgCase = "TestConfirmedBatch"
	}
	if os.Getenv("TEST_DATABASE_URL") != "" && !strings.Contains(log, "--- PASS: "+pgCase+" ") {
		t.Fatal(log)
	}
}

func TestBatchCommand(t *testing.T)         { testBatchCommand(t, false) }
func TestPlatformBatchCommand(t *testing.T) { testBatchCommand(t, true) }
func testBatchCommand(t *testing.T, platform bool) {
	files := batchFiles(t)
	files["internal/module/batch_test.go"] = `package module
 import(
 "context";"errors";"github.com/forgeplex/appkit/apperr";"net/http";"net/http/httptest";"os";"strings";"testing"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest/pgtest";"github.com/forgeplex/appkit/idem"
 "github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx"
 "example.org/catalog/internal/catalog";"example.org/catalog/internal/postgres";api "example.org/catalog/internal/http"
 )
 const base="catalog:create"
 const extra="catalog:distribute"
 func actor(ctx context.Context,perms ...string)context.Context{
 return appkit.WithActor(callctx.With(ctx,callctx.Meta{TenantID:"owner"}),appkit.Actor{UserID:"user",TenantID:"owner",Perms:perms})
 }
 func TestAccess(t *testing.T){
 svc:=&catalog.Service{}
 calls:=0
 svc.BindBatch(func(context.Context,func(context.Context,catalog.BatchWrites)error)error{calls++;return context.Canceled})
 ctx:=actor(t.Context(),base,extra)
 in:=catalog.CreateItemInput{ID:"1",Title:"test",Code:"abc"}
 other:=""
 if callctx.From(ctx).TenantID==""{other="tenant"}
 wrong:=appkit.WithActor(ctx,appkit.Actor{UserID:"user",TenantID:other,Perms:[]string{base,extra}})
 invalid:=[]context.Context{actor(ctx,base),actor(ctx,extra),wrong,callctx.With(wrong,callctx.Meta{TenantID:other}),callctx.With(ctx,callctx.Meta{TenantID:"other"}),tx.WithReadAllTenants(ctx),tx.With(ctx,1)}
 for _,c:=range append(invalid,t.Context()){
 if _,err:=svc.CreateItem(c,in);err==nil||calls!=0{t.Fatal("unauthorized write")}
 }
 h:=api.NewCreateItemHandler(nil,svc,func(w http.ResponseWriter,r *http.Request,_ map[string]string,_ http.Handler){calls++;w.WriteHeader(204)})
 for i,c:=range append([]context.Context{ctx},invalid...){
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/items?code=abc",strings.NewReader("{\"key\":\"1\",\"title\":\"test\"}"))
 r.Header.Set("Content-Type","application/json")
 r.Header.Set(idem.HeaderKey,"abcd-efgh-1234-5678")
 w:=httptest.NewRecorder()
 h.ServeHTTP(w,r)
 want:=403;if i==0{want=204};if calls!=1||w.Code!=want{t.Fatalf("replay case %d: %d %d %s",i,calls,w.Code,w.Body)}
 }
 }
 func TestScope(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"))
 if _,err:=pool.Exec(ctx,"CREATE TABLE catalog.seen(tenant text, xid text)");err!=nil{t.Fatal(err)}
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pool)
 c:=actor(ctx,base,extra)
 for _,id:=range []string{"wrong","denied","unauthorized","rollback","commit"}{
 out,err:=svc.CreateItem(c,catalog.CreateItemInput{ID:id,Title:"test",Code:"abc"})
 if (err==nil)!=(id=="commit")||err!=nil&&out.ID!=""{t.Fatal(id,out,err)}
 if id=="denied"&&(!apperr.Is(err,apperr.CodePermissionDenied)||apperr.From(err).Status()!=http.StatusForbidden||strings.Contains(apperr.From(err).Message(),"canceled")){t.Fatalf("authorization error: %v",err)}
 if id=="rollback"&&(!errors.Is(err,context.Canceled)||apperr.Is(err,apperr.CodePermissionDenied)){t.Fatalf("callback error: %v",err)}
 var effects,targets,txns,events int
 if e:=pool.QueryRow(ctx,"SELECT count(*),count(distinct tenant),count(distinct xid),(SELECT count(*) FROM catalog.outbox) FROM catalog.seen").Scan(&effects,&targets,&txns,&events);e!=nil{t.Fatal(e)}
 want:=0
 if id=="commit"{want=2}
 if effects!=want||targets!=want||events!=want||txns!=want/2||callctx.From(c).TenantID!="owner"{t.Fatal(id,effects,targets,txns,events)}
 }
 }`
	runBatchFixture(t, files, "internal/module/batch_test.go", platform)
}

func TestConfirmedBatchCommand(t *testing.T)         { testConfirmedBatchCommand(t, false) }
func TestConfirmedPlatformBatchCommand(t *testing.T) { testConfirmedBatchCommand(t, true) }
func testConfirmedBatchCommand(t *testing.T, platform bool) {
	files := batchFiles(t)
	files[APIFile] = strings.Replace(batchAPI(), batchDeclaration, batchDeclaration+"\n    confirmation: approve_batch", 1)
	files["internal/module/confirmation_test.go"] = `package module
 import(
  "context";"net/http";"net/http/httptest";"os";"strings";"testing"
  "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apperr"
  "github.com/forgeplex/appkit/apptest/pgtest";"github.com/forgeplex/appkit/callctx"
  "example.org/catalog/internal/catalog";"example.org/catalog/internal/postgres";api "example.org/catalog/internal/http"
 )
 func TestConfirmedBatch(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"))
 if _,err:=pool.Exec(ctx,"CREATE TABLE catalog.seen(tenant text, xid text)");err!=nil{t.Fatal(err)}
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pool)
 actor:=appkit.Actor{UserID:"user",TenantID:"owner",Perms:[]string{"catalog:create","catalog:distribute"}}
 principal:=func(c context.Context)context.Context{return appkit.WithActor(callctx.With(c,callctx.Meta{TenantID:"owner"}),actor)}
 if _,e:=svc.CreateItem(principal(ctx),catalog.CreateItemInput{ID:"commit",Title:"item",Code:"abc"});e==nil{t.Fatal("direct service bypass")}
 calls,replays:=0,0
 var body string
 verify:=func(c context.Context,req appkit.ConfirmationRequest)error{
 calls++
 if callctx.From(c).TenantID!="owner"||req.Operation!="catalog.CreateItem"||req.Method!="POST"||req.RequestURI!="/catalog/v1/items?code=abc"||string(req.Body)!=body{t.Fatal("wrong confirmation scope")}
 if req.ID!="approved"{return apperr.PermissionDenied("invalid")}
 return nil
 }
 replay:=func(w http.ResponseWriter,r *http.Request,_ map[string]string,next http.Handler){
 replays++
 if replays==3{w.WriteHeader(202);return}
 next.ServeHTTP(w,r)
 }
 m:=appkit.ModuleFunc("catalog",func(r *appkit.Registry)error{
 r.Permissions(appkit.PermissionDecl{Code:"catalog:create",Name:"create",Category:"catalog"},appkit.PermissionDecl{Code:"catalog:distribute",Name:"batch",Category:"catalog"})
 confirm:=r.CommandConfirmation("CreateItem","approve_batch","tenant")
 r.MountOperation("CreateItem","POST /catalog/v1/items","catalog:create",api.NewCreateItemHandler(nil,svc,replay,confirm))
 return nil
 })
 identity:=appkit.Middleware(func(next http.Handler)http.Handler{return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
 next.ServeHTTP(w,r.WithContext(principal(r.Context())))
 })})
 a:=appkit.New([]appkit.Module{m},identity,appkit.Security(appkit.SecurityMixed),appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.CreateItem",Audience:"user"}),appkit.ConfirmCommands("approve_batch",verify))
 if e:=a.BuildHandlers(ctx);e!=nil{t.Fatal(e)}
 post:=func(id,proof string)int{
 body="{ \"key\":\""+id+"\", \"title\":\"item\" }"
 r:=httptest.NewRequest("POST","/catalog/v1/items?code=abc",strings.NewReader(body))
 r.Header.Set("Content-Type","application/json")
 r.Header.Set("Idempotency-Key","request-for-"+id)
 if proof!=""{r.Header.Set("X-Action-Auth-ID",proof)}
 w:=httptest.NewRecorder();a.Handler().ServeHTTP(w,r)
 return w.Code
 }
 check:=func(n int){
 t.Helper()
 var rows,targets,txns,events int
 if err:=pool.QueryRow(ctx,"SELECT count(*),count(distinct tenant),count(distinct xid),(SELECT count(*) FROM catalog.outbox) FROM catalog.seen").Scan(&rows,&targets,&txns,&events);err!=nil{t.Fatal(err)}
 if rows!=n||targets!=n||txns!=n/2||events!=n{t.Fatal(rows,targets,txns,events)}
 }
 grants:=actor.Perms
 for _,one:=range grants{
 actor.Perms=[]string{one}
 if post("commit","approved")!=403||calls!=0||replays!=0{t.Fatal("partial grants")}
 }
 actor.Perms=grants
 if post("commit","")!=403||calls!=0||replays!=0{t.Fatal("missing approval")}
 if post("rollback","approved")<400||replays!=1{t.Fatal("rollback")}
 check(0)
 if status:=post("commit","approved");status!=201||replays!=2{t.Fatal(status,replays)}
 check(2)
 actor.Perms=grants[:1]
 if post("commit","approved")!=403||calls!=2||replays!=2{t.Fatal("revoked permission")}
 actor.Perms=grants
 if post("commit","expired")!=403||replays!=2{t.Fatal("expired approval")}
 if post("commit","approved")!=202||calls!=4||replays!=3{t.Fatal("retry")}
 check(2)
 }`
	runBatchFixture(t, files, "internal/module/confirmation_test.go", platform)
}
