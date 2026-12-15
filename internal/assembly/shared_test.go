package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const sharedProject = typedProject + "tenant: true\nsharedTables: [currencies]\nsettings: true\n"
const selector = "sharedWhen: {field: code, value: global, permission: catalog:manage-global}"

func sharedAPI() string {
	return ops + strings.Replace(readOp, "permission: catalog:read", "public: true", 1) + strings.Replace(writeOp, "inbox: catalog.item.create.v1", "rules: {code: {enum: [tenant, global]}}\n    "+selector, 1) + typedRoutes
}

func TestSharedDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(sharedProject))
	if err != nil {
		t.Fatal(err)
	}
	api := sharedAPI()
	if _, err := Render(p, []byte(api)); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{
		"value: global": "value: missing", "catalog:manage-global": "billing:manage-global", "code: query.code": "code: body.code",
		"permission: catalog:create": "public: true", "tenant, global": "tenant, global, other", "field: code": "field: missing",
		"enum: [tenant, global]": "optional: true", selector: selector + "\n    inbox: catalog.item.create.v1",
		"permission: catalog:manage-global": "permission: catalog:create",
		"action: create":                    "action: create\n    challenge: true",
	} {
		if _, err := Render(p, []byte(strings.Replace(api, from, to, 1))); err == nil {
			t.Errorf("accepted %s", to)
		}
	}
	for _, change := range []func(*manifest.Project){
		func(p *manifest.Project) { p.SharedTables = nil },
		func(p *manifest.Project) { p.Embedded = true },
		func(p *manifest.Project) { p.Tenant = false },
	} {
		q := *p
		change(&q)
		if _, err := Render(&q, []byte(api)); err == nil {
			t.Error("accepted invalid layout")
		}
	}
}

func TestSharedCommand(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[declaration] = sharedProject
	files[APIFile] = sharedAPI()
	delete(files, "catalog_test.go")
	files["db/migrations/0002_currencies.sql"] = "CREATE TABLE catalog.currencies (code text PRIMARY KEY);\n"
	files["internal/catalog/logic.go"] = strings.NewReplacer(
		"type Writes interface{", "type Writes interface{Scope(context.Context)(string,error);",
		"func createItem(_ context.Context,_ CommandScope", "func createItem(ctx context.Context,w CommandScope",
		"return CreateItemOutput{in.ID,in.Title},nil", "s,err:=w.Scope(ctx);return CreateItemOutput{in.ID,s},err",
	).Replace(files["internal/catalog/logic.go"])
	files["internal/postgres/scope.go"] = `package postgres
 import("context";"github.com/forgeplex/appkit/callctx")
 func(w *Writer)Scope(ctx context.Context)(string,error){
 var v string
 err:=w.db.QueryRow(ctx,"SELECT COALESCE(current_setting('app.tenant_id',true),'')").Scan(&v)
 return callctx.From(ctx).TenantID+"/"+v,err
 }`
	files["internal/module/scope_test.go"] = `package module
 import(
 "context";"net/http";"net/http/httptest";"os";"strings";"testing"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apperr";"github.com/forgeplex/appkit/apptest/pgtest"
 "github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx";"github.com/forgeplex/appkit/idem"
 "example.org/catalog/internal/postgres";"example.org/catalog/internal/catalog";api "example.org/catalog/internal/http"
 )
 func actor(ctx context.Context,perms ...string)context.Context{
 return appkit.WithActor(callctx.With(ctx,callctx.Meta{TenantID:"acme"}),appkit.Actor{UserID:"user",TenantID:"acme",Perms:perms})
 }
 const base="catalog:create"
 const extra="catalog:manage-global"
 func TestUnboundSharedCommand(t *testing.T){
 svc:=&catalog.Service{}
 in:=catalog.CreateItemInput{ID:"1",Title:"test",Code:"global"}
 out,err:=svc.CreateItem(actor(t.Context(),base,extra),in)
 if !apperr.Is(err,apperr.CodeUnavailable)||out.Title!=""{t.Fatal(out,err)}
 }
 func TestBeforeReplay(t *testing.T){
 svc:=&catalog.Service{}
 calls:=0
 svc.BindWrites(func(context.Context,bool,func(context.Context,catalog.Writes)error)error{calls++;return nil})
 in:=catalog.CreateItemInput{ID:"1",Title:"test",Code:"global"}
 ctx:=actor(t.Context(),base,extra)
 for _,c:=range []context.Context{actor(ctx,base),actor(ctx,extra),callctx.With(ctx,callctx.Meta{TenantID:"other"}),tx.WithReadAllTenants(ctx),tx.With(ctx,1)}{
 if _,err:=svc.CreateItem(c,in);err==nil||calls!=0{t.Fatal("unauthorized write")}
 }
 h:=api.NewCreateItemHandler(nil,svc,func(w http.ResponseWriter,_ *http.Request,_ map[string]string,_ http.Handler){calls++;w.WriteHeader(204)})
 for i,c:=range []context.Context{ctx,actor(ctx,base)}{
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/items?code=global",strings.NewReader("{\"key\":\"1\",\"title\":\"test\"}"))
 r.Header.Set("Content-Type","application/json")
 r.Header.Set(idem.HeaderKey,"abcd-efgh-1234-5678")
 w:=httptest.NewRecorder()
 h.ServeHTTP(w,r)
 if calls!=1||w.Code!=[]int{204,403}[i]{t.Fatalf("replay %d %d %s",calls,w.Code,w.Body)}
 }
 }
 func TestScope(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"),postgres.TenantIsolation())
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pool)
 for _,tc:=range []struct{scope,want string}{{"tenant","acme/acme"},{"global","acme/"},{"tenant","acme/acme"}}{
 out,err:=svc.CreateItem(actor(ctx,base,extra),catalog.CreateItemInput{ID:"1",Title:"test",Code:tc.scope})
 if err!=nil||out.Title!=tc.want{t.Fatalf("%s: %v %v",tc.scope,out,err)}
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

// The selector belongs only to CreateItem. An unrelated Inbox command in
// the same module must keep its tenant transactor and normal write binding.
func TestSharedCommandWithSiblingInbox(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[declaration] = sharedProject
	sibling := strings.NewReplacer("CreateItem", "ImportOrder", "catalog/v1/items", "catalog/v1/orders", "catalog.item.create.v1", "catalog.order.import.v1").Replace(writeOp)
	files[APIFile] = strings.Replace(sharedAPI(), typedRoutes, sibling+typedRoutes, 1)
	files["internal/catalog/logic.go"] += `
 func(*Service)AuthorizeImportOrder(context.Context,ImportOrderInput)error{return nil}
 func importOrder(_ context.Context,_ CommandScope,in ImportOrderInput)(ImportOrderOutput,error){return ImportOrderOutput{in.ID,in.Title},nil}
 `
	files["db/migrations/0002_currencies.sql"] = "CREATE TABLE catalog.currencies (code text PRIMARY KEY);\n"
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-run", "^$", "./internal/module")
}
