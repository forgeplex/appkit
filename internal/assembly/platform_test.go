package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func platformAPI() string {
	return ops + strings.Replace(readOp, "action: read", "action: read\n    scope: platform", 1) + strings.Replace(writeOp, "inbox: catalog.item.create.v1", "scope: platform", 1) + typedRoutes
}

func TestPlatformDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(sharedProject))
	if err != nil {
		t.Fatal(err)
	}
	api := platformAPI()
	if _, err := Render(p, []byte(api)); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"scope: platform", "scope: tenantless"},
		{"permission: catalog:read", "public: true"},
		{"permission: catalog:create", "permission: catalog:create\n    challenge: true"},
		{"permission: catalog:create", "permission: catalog:create\n    inbox: catalog.item.create.v1"},
		{"action: read", "action: read\n    invalidateLocal: true"},
		{"permission: catalog:create", "permission: catalog:create\n    rules: {code: {enum: [tenant, global]}}\n    " + selector},
	} {
		if _, err := Render(p, []byte(strings.Replace(api, change[0], change[1], 1))); err == nil {
			t.Errorf("accepted %s", change[1])
		}
	}
	for _, alter := range []func(*manifest.Project){
		func(p *manifest.Project) { p.Tenant = false },
		func(p *manifest.Project) { p.SharedTables = nil },
		func(p *manifest.Project) { p.Embedded = true },
	} {
		q := *p
		alter(&q)
		if _, err := Render(&q, []byte(api)); err == nil {
			t.Error("accepted invalid platform layout")
		}
	}
}

func TestPlatformOperations(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[declaration] = sharedProject
	files[APIFile] = strings.Replace(platformAPI(), "permission: catalog:create", "permission: catalog:create\n    invalidateLocal: true", 1)
	delete(files, "catalog_test.go")
	files["db/migrations/0002_currencies.sql"] = "CREATE TABLE catalog.currencies (code text PRIMARY KEY DEFERRABLE INITIALLY DEFERRED);\n"
	files["internal/catalog/logic.go"] = strings.NewReplacer(
		"type state struct{}", "type state struct{Invalidated []string}\nfunc(s *Service)invalidateCreateItem(id string){s.Invalidated=append(s.Invalidated,id)}",
		"type Writes interface{", "type Writes interface{Save(context.Context,string)error;",
		"func createItem(_ context.Context,_ CommandScope", "func createItem(ctx context.Context,w CommandScope",
		"return CreateItemOutput{in.ID,in.Title},nil", "return CreateItemOutput{in.ID,in.Title},w.Save(ctx,in.Code)",
		"AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", "AuthorizeCreateItem(_ context.Context,in CreateItemInput)error{if in.Code==\"deny\"{return context.Canceled};return nil}",
	).Replace(files["internal/catalog/logic.go"])
	files["internal/postgres/scope.go"] = `package postgres
 import "context"
 func(w *Writer)Save(ctx context.Context,code string)error{
 _,err:=w.db.Exec(ctx,"INSERT INTO catalog.currencies(code) VALUES ($1)",code)
 return err
 }`
	files["internal/module/platform_test.go"] = `package module
 import(
 "context";"net/http";"net/http/httptest";"os";"strings";"testing"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest/pgtest"
 "github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx";"github.com/forgeplex/appkit/idem"
 "example.org/catalog/internal/postgres";"example.org/catalog/internal/catalog";api "example.org/catalog/internal/http"
 )
 func admin(ctx context.Context)context.Context{return appkit.WithActor(ctx,appkit.Actor{UserID:"admin",Perms:[]string{"catalog:read","catalog:create"}})}
 func TestPlatformBoundary(t *testing.T){
 svc:=&catalog.Service{}
 writes,replays:=0,0
 svc.BindWrites(func(_ context.Context,shared bool,_ func(context.Context,catalog.Writes)error)error{
 if !shared{t.Fatal("tenant write selected")};writes++;return nil
 })
 good:=admin(t.Context())
 read:=catalog.GetItemInput{ID:"1"}
 in:=catalog.CreateItemInput{ID:"1",Title:"test",Code:"usd"}
 h:=api.NewCreateItemHandler(nil,svc,func(w http.ResponseWriter,_ *http.Request,_ map[string]string,_ http.Handler){replays++;w.WriteHeader(204)})
 request:=func(ctx context.Context)int{
 r:=httptest.NewRequestWithContext(ctx,"POST","/catalog/v1/items?code=usd",strings.NewReader("{\"key\":\"1\",\"title\":\"test\"}"))
 r.Header.Set("Content-Type","application/json");r.Header.Set(idem.HeaderKey,"abcd-efgh-1234-5678")
 w:=httptest.NewRecorder();h.ServeHTTP(w,r);return w.Code
 }
 if request(good)!=204||replays!=1{t.Fatal("expected replay")}
 tenant:=appkit.WithActor(good,appkit.Actor{UserID:"admin",TenantID:"t",Perms:[]string{"catalog:read","catalog:create"}})
 for i,c:=range []context.Context{t.Context(),appkit.WithActor(good,appkit.Actor{UserID:"admin"}),tenant,
 callctx.With(tenant,callctx.Meta{TenantID:"t"}),callctx.With(good,callctx.Meta{TenantID:"t"}),
 tx.WithReadAllTenants(good),tx.With(good,1)}{
 if _,err:=svc.GetItem(c,read);err==nil{t.Fatalf("read %d",i)}
 if _,err:=svc.CreateItem(c,in);err==nil||writes!=0||request(c)!=403||replays!=1{t.Fatalf("write or replay %d",i)}
 }
 if out,err:=svc.GetItem(good,read);err!=nil||out.Title!="read"{t.Fatal(out,err)}
 denied:=in;denied.Code="deny"
 if _,err:=svc.CreateItem(good,denied);err==nil||writes!=0{t.Fatal("object authorization skipped")}
 if len(svc.Invalidated)!=0{t.Fatal("replay or rejected call invalidated cache")}
 if _,err:=svc.CreateItem(good,in);err!=nil||writes!=1{t.Fatal(err,writes)}
 }
 func TestPlatformDatabase(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"),postgres.TenantIsolation())
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pool)
 if _,err:=svc.CreateItem(admin(ctx),catalog.CreateItemInput{ID:"1",Title:"test",Code:"usd"});err!=nil{t.Fatal(err)}
 if _,err:=svc.CreateItem(admin(ctx),catalog.CreateItemInput{ID:"2",Title:"test",Code:"usd"});err==nil{t.Fatal("duplicate currency accepted")}
 if len(svc.Invalidated)!=1||svc.Invalidated[0]!="1"{t.Fatal(svc.Invalidated)}
 var n int
 if err:=pool.QueryRow(ctx,"SELECT count(*) FROM catalog.currencies WHERE code='usd'").Scan(&n);err!=nil||n!=1{t.Fatal(n,err)}
 }`
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/module")
}
