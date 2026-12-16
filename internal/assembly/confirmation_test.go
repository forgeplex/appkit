package assembly

import (
	"github.com/forgeplex/appkit/internal/manifest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfirmedCommand(t *testing.T) {
	files := typedFixture(t)
	files[declaration] = typedProject + "settings: true\ntenant: true\n"
	const policy = "confirmation: approve_item"
	files[APIFile] = strings.Replace(files[APIFile], "inbox: catalog.item.create.v1", policy, 1)
	p, err := manifest.ParseV2([]byte(files[declaration]))
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{"challenge: true", "inbox: catalog.item.create.v1", "scope: platform"} {
		if _, err := Render(p, []byte(strings.Replace(files[APIFile], policy, policy+"\n    "+extra, 1))); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
	for _, spec := range []string{
		strings.Replace(files[APIFile], policy, "confirmation: invalid/name", 1),
		strings.Replace(files[APIFile], "action: read", "action: read\n    "+policy, 1),
	} {
		if _, err := Render(p, []byte(spec)); err == nil {
			t.Error("accepted invalid confirmation")
		}
	}
	p.Tenant = false
	if _, err := Render(p, []byte(files[APIFile])); err == nil {
		t.Error("accepted non-tenant confirmation")
	}
	const logic = "internal/catalog/logic.go"
	files[logic] = strings.Replace(files[logic], "AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}", `AuthorizeCreateItem(_ context.Context,in CreateItemInput)error{if in.ID=="blocked"{return context.Canceled};return nil}`, 1)
	files["internal/http/confirmation_test.go"] = `package http_test
 import(
 "context";"net/http";"net/http/httptest";"strings";"testing";"log/slog"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/apperr"
 api "example.org/catalog/internal/http"
 "example.org/catalog/internal/catalog"
 )
 func TestApproval(t *testing.T){
 svc:=&catalog.Service{}
 calls,replays,writes:=0,0,0
 svc.BindWrites(func(tc context.Context,fn func(context.Context,catalog.Writes)error)error{
 writes++;return fn(tc,nil)
 })
 raw:="{ \"key\":\"k1\", \"title\": \"item\" }"
 ctx:=appkit.WithActor(callctx.With(t.Context(),callctx.Meta{TenantID:"tenant"}),appkit.Actor{UserID:"actor",TenantID:"tenant",Perms:[]string{"catalog:create"}})
 if _,err:=svc.CreateItem(ctx,catalog.CreateItemInput{ID:"k1",Title:"item",Code:"b"});err==nil||writes!=0{t.Fatal("direct service call")}
 verify:=func(c context.Context,req appkit.ConfirmationRequest)error{
 calls++
 if req.Operation!="catalog.CreateItem"||req.Method!="POST"||req.RequestURI!="/catalog/v1/items?code=b"||string(req.Body)!=raw{t.Fatal("confirmation request does not match input")}
 if req.ID!="approved"{return apperr.PermissionDenied("invalid")}
 clear(req.Body)
 return nil
 }
 replay:=func(w http.ResponseWriter,r *http.Request,fields map[string]string,next http.Handler){
 replays++
 if fields["title"]!="item"{t.Fatal("changed by verifier")}
 if replays==2{w.WriteHeader(202);return}
 next.ServeHTTP(w,r)
 }
 m:=appkit.ModuleFunc("catalog",func(r *appkit.Registry)error{
 r.Permissions(appkit.PermissionDecl{Code:"catalog:create",Name:"create",Category:"catalog"})
 confirm:=r.CommandConfirmation("CreateItem","approve_item","tenant")
 r.MountOperation("CreateItem","POST /catalog/v1/items","catalog:create",api.NewCreateItemHandler(slog.Default(),svc,replay,confirm))
 return nil
 })
 identity:=appkit.Middleware(func(next http.Handler)http.Handler{return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
   next.ServeHTTP(w,r.WithContext(ctx))
 })})
 a:=appkit.New([]appkit.Module{m},identity,appkit.Security(appkit.SecurityMixed),appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.CreateItem",Audience:"user"}),appkit.ConfirmCommands("approve_item",verify))
 if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 request:=func(body,id string)int{
 r:=httptest.NewRequest("POST","/catalog/v1/items?code=b",strings.NewReader(body))
 r.Header.Set("Content-Type","application/json")
 r.Header.Set("Idempotency-Key","key")
 if id!=""{r.Header.Set("X-Action-Auth-ID",id)}
 w:=httptest.NewRecorder();a.Handler().ServeHTTP(w,r)
 return w.Code
 }
 if request("not json","approved")<400||request(strings.Replace(raw,"k1","blocked",1),"approved")<400||request(raw,"")!=403||calls!=0{t.Fatalf("failed before confirmation calls=%d",calls)}
 if status:=request(raw,"approved");status!=201||writes!=1{t.Fatalf("create status %d calls=%d writes=%d",status,calls,writes)}
 if status:=request(raw,"invalid");status!=403||replays!=1{t.Fatalf("denied before replay status=%d replays=%d",status,replays)}
 if status:=request(raw,"approved");status!=202||writes!=1||calls!=3{t.Fatal("replay did not reauthorize")}
 }
 `
	testConfirmedProgram(t, files, "tenant")
	files[declaration] = sharedProject
	files[APIFile] = strings.Replace(files[APIFile], policy, policy+"\n    scope: platform", 1)
	files["db/migrations/0002_currencies.sql"] = "CREATE TABLE catalog.currencies (code text PRIMARY KEY);\n"
	const testFile = "internal/http/confirmation_test.go"
	files[testFile] = strings.NewReplacer(
		"tc context.Context,fn", "tc context.Context,shared bool,fn",
		"writes++;", "if !shared{t.Fatal(\"tenant write selected\")};writes++;",
		`TenantID:"tenant"`, `TenantID:""`,
		`"approve_item","tenant"`, `"approve_item","platform"`,
		"appkit.ConfirmCommands(", "appkit.ConfirmPlatformCommands(",
	).Replace(files[testFile])
	testConfirmedProgram(t, files, "platform")
}

func testConfirmedProgram(t *testing.T, files map[string]string, scope string) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	module, err := os.ReadFile(filepath.Join(dir, "internal/module/module.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(module), `reg.CommandConfirmation("CreateItem", "approve_item", "`+scope+`")`) {
		t.Fatalf("missing %s binding", scope)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/http", "./internal/module")
}
