package assembly

import (
	"github.com/forgeplex/appkit/internal/manifest"
	"strings"
	"testing"
)

const targetSelector = "tenantFrom: {field: code, permission: catalog:delegate}"
const tenantProject = typedProject + "settings: true\ntenant: true\n"

func tenantAPI() string {
	return strings.NewReplacer("code: query.code", "code: body.owner", "inbox: catalog.item.create.v1", "rules: {code: {format: uuid}}\n    "+targetSelector+"\n    invalidateLocal: true").Replace(ops + readOp + writeOp + typedRoutes)
}
func TestTenantFromDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(tenantProject))
	if err != nil {
		t.Fatal(err)
	}
	api := tenantAPI()
	for _, doc := range []string{api, strings.Replace(api, "invalidateLocal: true", "invalidateLocal: false", 1)} {
		if _, err = Render(p, []byte(doc)); err != nil {
			t.Fatal(err)
		}
	}
	for _, change := range [][2]string{
		{"body.owner", "query.owner"}, {"field: code", "field: missing"}, {"format: uuid", "optional: true, format: uuid"}, {"format: uuid", "format: integer"},
		{"format: uuid", "max_length: 63"}, {"format: uuid", "format: tenant_key, optional: true"},
		{"permission: catalog:create", "public: true"}, {"action: create", "action: create\n    challenge: true"},
		{"catalog:delegate", "catalog:create"}, {"catalog:delegate", "foreign:delegate"},
		{targetSelector, targetSelector + "\n    inbox: catalog.item.create.v1"},
		{targetSelector, targetSelector + "\n    " + selector},
	} {
		bad := strings.Replace(api, change[0], change[1], 1)
		if _, err := Render(p, []byte(bad)); err == nil {
			t.Errorf("accepted %s", change[1])
		}
	}
	for _, change := range []func(*manifest.Project){func(p *manifest.Project) { p.Tenant = false }, func(p *manifest.Project) { p.Embedded = true }, func(p *manifest.Project) { p.Postgres = false }} {
		q := *p
		change(&q)
		if _, err := Render(&q, []byte(api)); err == nil {
			t.Error("accepted unsupported project")
		}
	}
}

func TestTenantFromCommand(t *testing.T) {
	for _, format := range []string{"uuid", "tenant_key"} {
		t.Run(format, func(t *testing.T) { testTenantCommand(t, format) })
	}
}
func testTenantCommand(t *testing.T, format string) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[declaration] = tenantProject
	files[APIFile] = strings.Replace(tenantAPI(), targetSelector, targetSelector+"\n    snapshot: {origin: string, target: string}", 1)
	delete(files, "catalog_test.go")
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.NewReplacer(
		"import(", "import (\n\"github.com/forgeplex/appkit/callctx\"\n\"github.com/forgeplex/appkit/tx\"\n",
		"func(*Service)AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", `func(*Service)AuthorizeCreateItem(ctx context.Context,in CreateItemInput)error{if in.ID=="blocked"{return context.Canceled};return nil}`,
		"type state struct{}", "type state struct{Invalidated string; Loads int}",
		"type Writes interface{", "type Writes interface{Scope(context.Context)(string,error);",
		"func createItem(_ context.Context,_ CommandScope,in CreateItemInput)", "func createItem(ctx context.Context,w CommandScope,in CreateItemInput,snap createItemSnapshot)",
		"return CreateItemOutput{in.ID,in.Title},nil", `if !tx.HasTx(ctx)||snap.Target!=in.Code{return CreateItemOutput{},context.Canceled}
 s,err:=w.Scope(ctx);return CreateItemOutput{in.ID,snap.Origin+"/"+s},err`,
	).Replace(files[logic]) + `
 func(s *Service)loadCreateItemSnapshot(ctx context.Context,in CreateItemInput)(createItemSnapshot,error){
 s.Loads++
 if tx.HasTx(ctx)||in.ID=="unavailable"{return createItemSnapshot{},context.DeadlineExceeded}
 return createItemSnapshot{Origin:callctx.From(ctx).TenantID,Target:in.Code},nil
 }
 func(s *Service)invalidateCreateItem(tenant,id string){s.Invalidated=tenant+"/"+id}
 `
	files["internal/postgres/target.go"] = `package postgres
 import("context";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx")
 func(w *Writer)Scope(ctx context.Context)(string,error){
 var v string
 err:=w.db.QueryRow(ctx,"SELECT current_setting('app.tenant_id')").Scan(&v)
 actor,_:=appkit.ActorFrom(ctx)
 return actor.TenantID+"/"+callctx.From(ctx).TenantID+"/"+v,err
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
 const caller="11111111-1111-4111-8111-111111111111"
 const other="22222222-2222-4222-8222-222222222222"
 func actor(ctx context.Context,perms ...string)context.Context{
 return appkit.WithActor(callctx.With(ctx,callctx.Meta{TenantID:caller}),appkit.Actor{UserID:"user",TenantID:caller,Perms:perms})
 }
 func TestBeforeReplay(t *testing.T){
 svc:=&catalog.Service{}
 calls:=0
 svc.BindWrites(func(context.Context,func(context.Context,catalog.Writes)error)error{calls++;return nil})
 ctx:=actor(t.Context(),base,extra)
 in:=catalog.CreateItemInput{ID:"1",Title:"test",Code:other}
 for _,c:=range []context.Context{t.Context(),actor(ctx,base),actor(ctx,extra),callctx.With(ctx,callctx.Meta{TenantID:other}),tx.WithReadAllTenants(ctx),tx.With(ctx,1)}{
 if _,err:=svc.CreateItem(c,in);err==nil||calls!=0{t.Fatal("unauthorized write")}
 }
 for _,bad:=range []string{"","invalid","00000000-0000-0000-0000-000000000000"}{
 in.Code=bad
 if _,err:=svc.CreateItem(ctx,in);err==nil||calls!=0{t.Fatal("invalid target")}
 }
 in.ID="blocked";in.Code=other
 if _,err:=svc.CreateItem(ctx,in);err!=context.Canceled||calls!=0{t.Fatal("missing object authorization",err)}
 h:=api.NewCreateItemHandler(nil,svc,func(w http.ResponseWriter,r *http.Request,_ map[string]string,_ http.Handler){
 if callctx.From(r.Context()).TenantID!=caller{t.Fatal("replay context was changed")}
 calls++;w.WriteHeader(204)})
 for i,c:=range []context.Context{ctx,actor(ctx,base)}{
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/items",strings.NewReader("{\"key\":\"1\",\"title\":\"test\",\"owner\":\""+other+"\"}"))
 r.Header.Set("Content-Type","application/json")
 r.Header.Set(idem.HeaderKey,"abcd-efgh-1234-5678")
 w:=httptest.NewRecorder()
 h.ServeHTTP(w,r)
 if calls!=1||w.Code!=[]int{204,403}[i]{t.Fatalf("replay %d %d %s",calls,w.Code,w.Body)}
 }
 if svc.Loads!=0{t.Fatal("denied or replayed input read a snapshot")}
 in.ID="unavailable"
 if _,err:=svc.CreateItem(ctx,in);err!=context.DeadlineExceeded||svc.Loads!=1||calls!=1||svc.Invalidated!=""{t.Fatal("snapshot failure reached writer or cache",err)}
 }
 func TestScope(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"))
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pgtx.NewTenant(pool))
 for index,target:=range []string{caller,other,caller}{
 c:=actor(ctx,base)
 if target==other{c=actor(ctx,base,extra)}
 out,err:=svc.CreateItem(c,catalog.CreateItemInput{ID:"1",Title:"test",Code:target})
 if err!=nil||svc.Loads!=index+1||out.Title!=caller+"/"+caller+"/"+target+"/"+target||svc.Invalidated!=target+"/1"||callctx.From(c).TenantID!=caller{t.Fatal(target,out,svc.Invalidated,err)}
 }
 }`
	if format == "tenant_key" {
		files[APIFile] = strings.Replace(files[APIFile], "format: uuid", "format: tenant_key", 1)
		const testFile = "internal/module/target_test.go"
		files[testFile] = strings.NewReplacer("11111111-1111-4111-8111-111111111111", "tenant-origin", "22222222-2222-4222-8222-222222222222", "tenant-target", `"invalid"`, `"Tenant-Target","tenant/target","tenant-target "`).Replace(files[testFile])
	}
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/module")
}

func TestTenantFromWithoutProtocol(t *testing.T) {
	dir := t.TempDir()
	base := typedFixture(t)
	for _, name := range []string{"go.mod", "db/migrations/0001_catalog.sql", "sqlc.yaml"} {
		write(t, dir, name, []byte(base[name]))
	}
	write(t, dir, declaration, []byte(project+"tenant: true\n"))
	api := strings.TrimSuffix(tenantAPI(), typedRoutes)
	api = strings.Replace(api, "    invalidateLocal: true", "", 1)
	write(t, dir, APIFile, []byte(api))
	write(t, dir, "internal/catalog/items.go", []byte(`package catalog
import ("context";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx")
type Store interface{Ping(context.Context) error}
type Writes interface{}
func(*Service)getItem(context.Context,GetItemInput)(GetItemOutput,error){return GetItemOutput{},nil}
func(*Service)AuthorizeCreateItem(ctx context.Context,in CreateItemInput)error{
 if tx.HasTx(ctx)||callctx.From(ctx).TenantID!="origin"||in.ID=="blocked"{return context.Canceled}
 return nil
}
func createItem(ctx context.Context,_ CommandScope,in CreateItemInput)(CreateItemOutput,error){
 a,_:=appkit.ActorFrom(ctx)
 if !tx.HasTx(ctx)||a.TenantID!="origin"||callctx.From(ctx).TenantID!=in.Code{return CreateItemOutput{},context.Canceled}
 return CreateItemOutput{ID:in.ID,Title:in.Title},nil
}
`))
	write(t, dir, "internal/postgres/target_test.go", []byte(`package postgres
import ("context";"os";"testing";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/pgtx";"github.com/forgeplex/appkit/apptest/pgtest";"example.org/catalog/internal/catalog")
func TestTarget(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,"catalog",os.DirFS("../../db/migrations"))
 svc:=NewService(catalog.Dependencies{},pgtx.NewTenant(pool))
 ctx=callctx.With(ctx,callctx.Meta{TenantID:"origin"})
 a:=appkit.Actor{UserID:"u",TenantID:"origin",Perms:[]string{"catalog:create"}}
 in:=catalog.CreateItemInput{ID:"1",Title:"item",Code:"22222222-2222-4222-8222-222222222222"}
 if _,err:=svc.CreateItem(appkit.WithActor(ctx,a),in);err==nil{t.Fatal("missing delegation")}
 a.Perms=append(a.Perms,"catalog:delegate")
 ctx=appkit.WithActor(ctx,a)
 if out,err:=svc.CreateItem(ctx,in);err!=nil||out.ID!="1"||callctx.From(ctx).TenantID!="origin"{t.Fatal(out,err)}
 in.ID="blocked"
 if _,err:=svc.CreateItem(ctx,in);err!=context.Canceled{t.Fatal("object check skipped",err)}
}
`))
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./...")
}
