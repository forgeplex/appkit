package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const intakeSpec = ops + `  - name: SubmitItem
    resource: catalog/v1/items
    action: intake
    public: true
    input: {attempt_key: body.attempt_key, label: body.label}
    rules:
      attempt_key: {sensitive: true, format: uuid, max_length: 36}
      label: {sensitive: true, max_length: 12}
      receipt: {format: uuid}
    output: [receipt]
` + typedRoutes

func TestIntakeDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(sharedProject))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(p, []byte(intakeSpec)); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{"SubmitItem", "CreateItem"}, {"action: intake", "action: create"}, {"public: true", "permission: catalog:write"},
		{"body.label", "query.label"}, {"body.label", "body.user_id"}, {"max_length: 12", "max_length: 4097"},
		{"sensitive: true, max_length: 12", "optional: true, max_length: 12"},
		{"format: uuid, max_length: 36", "optional: true, format: uuid, max_length: 36"},
		{"[receipt]", "[receipt, secret]"}, {"receipt: {format: uuid}", "receipt: {optional: true, format: uuid}"},
		{"public: true", "public: true\n    scope: platform"},
		{"public: true", "public: true\n    inbox: catalog.item.submit.v1"},
		{"public: true", "public: true\n    snapshot: {extra: string}"},
	} {
		if _, err := Render(p, []byte(strings.Replace(intakeSpec, change[0], change[1], 1))); err == nil {
			t.Errorf("accepted %v", change)
		}
	}
	for _, alter := range []func(*manifest.Project){
		func(p *manifest.Project) { p.Tenant = false }, func(p *manifest.Project) { p.Postgres = false },
		func(p *manifest.Project) { p.SharedTables = nil }, func(p *manifest.Project) { p.Embedded = true },
	} {
		q := *p
		alter(&q)
		if _, err := Render(&q, []byte(intakeSpec)); err == nil {
			t.Error("invalid topology accepted")
		}
	}
}

func TestIntakeOperations(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[declaration] = sharedProject
	files[APIFile] = intakeSpec
	delete(files, "catalog_test.go")
	files["db/migrations/0002_currencies.sql"] = "CREATE TABLE catalog.currencies (code text PRIMARY KEY);\n"
	files["internal/catalog/logic.go"] = `package catalog
 import ("context";"github.com/forgeplex/appkit")
 type state struct{}
 type Writes interface{StoreSubmitItem(context.Context,SubmitItemInput)(SubmitItemOutput,error)}
 func protocolPermissions()[]appkit.PermissionDecl{return nil}
 func submitItem(in SubmitItemInput)(SubmitItemInput,error){
   if in.Label=="replace"{in.AttemptKey="12345678-0000-4000-8000-000000000000"}
   return in,nil
 }
 `
	files["internal/postgres/submit.go"] = `package postgres
 import ("context";"example.org/catalog/internal/catalog")
 func(w *Writer)StoreSubmitItem(ctx context.Context,in catalog.SubmitItemInput)(catalog.SubmitItemOutput,error){
 _,err:=w.db.Exec(ctx,"INSERT INTO catalog.currencies(code) VALUES ($1) ON CONFLICT DO NOTHING",in.AttemptKey)
 if in.Label=="invalid"{return catalog.SubmitItemOutput{},err}
 return catalog.SubmitItemOutput{Receipt:in.AttemptKey},err
 }`
	files["internal/module/intake_test.go"] = `package module
 import(
 "context";"fmt";"net/http/httptest";"os";"strings";"testing"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest/pgtest"
 "github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx"
 "example.org/catalog/internal/postgres";"example.org/catalog/internal/catalog";api "example.org/catalog/internal/http"
 )
 const attempt="12345678-0000-4000-8000-000000000001"
 func TestBoundary(t *testing.T){
 in:=catalog.SubmitItemInput{AttemptKey:attempt,Label:"private"}
 if strings.Contains(fmt.Sprintf("%#v",in),"private"){t.Fatal("logged form")}
 svc:=&catalog.Service{}
 svc.BindWrites(func(context.Context,bool,func(context.Context,catalog.Writes)error)error{t.Fatal("unexpected transaction");return nil})
 for _,ctx:=range []context.Context{
 appkit.WithActor(t.Context(),appkit.Actor{UserID:"owner"}),
 appkit.WithServicePrincipal(t.Context(),appkit.ServicePrincipal{Subject:"x"}),
 callctx.With(t.Context(),callctx.Meta{TenantID:"owner"}),
 callctx.With(t.Context(),callctx.Meta{Caller:"service"}),
 tx.With(t.Context(),struct{}{}),tx.WithReadAllTenants(t.Context()),
 }{
 if _,err:=svc.SubmitItem(ctx,in);err==nil{t.Fatal("authority accepted")}
 }
 in.Label="replace"
 if _,err:=svc.SubmitItem(t.Context(),in);err==nil{t.Fatal("replaced attempt key")}
 }
 func TestIntakeDatabase(t *testing.T){
 ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"),postgres.TenantIsolation())
 svc:=&catalog.Service{}
 postgres.BindWrites(svc,pool)
 h:=api.NewSubmitItemHandler(nil,svc)
 const path="/catalog/v1/items/intake"
 for _,tc:=range []struct{label,suffix,key string;status,total int}{
 {"ok","?x=y","",422,0},{"ok","","other",422,0},{"invalid","","",500,0},{"ok","","",201,1},{"ok","","",201,1},
 }{
 body:=fmt.Sprintf("{\"attempt_key\":\"%s\",\"label\":\"%s\"}",attempt,tc.label)
 r:=httptest.NewRequestWithContext(ctx,"POST",path+tc.suffix,strings.NewReader(body))
 r.Header.Set("Content-Type","application/json")
 if tc.key!=""{r.Header.Set("Idempotency-Key",tc.key)}
 res:=httptest.NewRecorder()
 h.ServeHTTP(res,r)
 if res.Code!=tc.status||res.Header().Get("Cache-Control")!="no-store"{t.Fatal(res.Code,res.Body)}
 var n int
 if err:=pool.QueryRow(ctx,"SELECT count(*) FROM catalog.currencies").Scan(&n);err!=nil||n!=tc.total{t.Fatal(n,err)}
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
