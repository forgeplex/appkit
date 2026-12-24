package assembly

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func TestMiddlewareDeclaration(t *testing.T) {
	for _, bad := range []string{
		"postgres, middleware: null", "postgres, middleware: [Quota, null]", "postgres, middleware: []", "command, middleware: [Check]", "embedded, middleware: [Check]",
		"postgres, middleware: [Check, Check]", "postgres, middleware: [unexported]",
		"postgres, middleware: [pkg.Check]", "postgres, middleware: [Check-A]",
	} {
		_, err := manifest.ParseV2([]byte(strings.Replace(fleet, "postgres, commandFlags: true", bad, 1)))
		if err == nil || !strings.Contains(err.Error(), "middleware") {
			t.Errorf("accepted %s or unrelated error: %v", bad, err)
		}
	}
	before := MigrationInventory{Targets: []MigrationTarget{{Target: "shop", Middleware: []string{"First", "Second"}}}}
	after := MigrationInventory{Targets: []MigrationTarget{{Target: "shop", Middleware: []string{"Second", "First"}}}}
	if changes := inspectionDiff(before, after); len(changes) != 1 || changes[0].Change != "target_changed" {
		t.Fatal(changes)
	}
}

func TestGeneratedMiddleware(t *testing.T) {
	dir := systemFixture(t)
	decl := strings.Replace(fleet, "commandFlags: true", "requestGuard: true, observeResponse: true", 1)
	write(t, dir, declaration, []byte(decl))
	write(t, dir, "cmd/shop/program.go", []byte(`package main
import(
 "context"
 "net/http"
 "github.com/forgeplex/appkit/bootstrap"
 "github.com/forgeplex/appkit/bootstrap/entry"
 "github.com/forgeplex/appkit/httpserver"
)
var events []string
var receipt httpserver.AdmissionKey[string]
func options(f entry.Flags)(bootstrap.Options,[]httpserver.Admission,error){
 return bootstrap.Options{},[]httpserver.Admission{check("quota"),check("check")},nil
}
func check(name string)httpserver.Admission{
 return func(ctx context.Context,r httpserver.AdmissionRequest)(httpserver.Permit,error){
  events=append(events,name)
  r.OnRelease(func(){events=append(events,"release "+name)})
  if name=="quota"{
   if err:=receipt.Set(r,"accepted");err!=nil{return httpserver.Permit{},err}
   if err:=r.SetResponseHeader("X-Receipt","verified");err!=nil{return httpserver.Permit{},err}
  }else if v,ok:=receipt.From(ctx);!ok||v!="accepted"{panic("missing context")}
  if err:=r.AfterResponse(func(ctx context.Context,res httpserver.Response){
    events=append(events,"after "+name+" "+http.StatusText(res.Status))
  });err!=nil{return httpserver.Permit{},err}
  if r.Header("X-Test-Deny")==name{return httpserver.Permit{},httpserver.RejectJSON(403,[]byte("{}"))}
  return httpserver.Permit{},nil
 }
}
func observeResponse(context.Context,httpserver.Response){events=append(events,"observe")}
`))
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo)))
	write(t, dir, "cmd/shop/target_test.go", []byte(`package main
import (
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"
 "github.com/forgeplex/appkit"
 "github.com/forgeplex/appkit/httpserver"
 "github.com/forgeplex/appkit/bootstrap"
 "github.com/forgeplex/appkit/bootstrap/entry"
)
func TestOrder(t *testing.T){
 f:=entry.Flags{}
 opts,checks,_:=options(f)
 for _,bad:=range [][]httpserver.Admission{nil,{}, {checks[1],nil},{nil,checks[0]}}{
  if _,err:=withTargetBindings(opts,bad,f);err==nil{t.Fatal("missing guard")}
 }
 if _,err:=withTargetBindings(bootstrap.Options{Admission:checks[1]},checks,f);err==nil{t.Fatal("two admission paths")}
 mig,err:=withTargetBindings(opts,nil,entry.Flags{MigrateOnly:true})
 if err!=nil||len(mig.AppOptions(bootstrap.Deps{}))!=1{t.Fatal("migration should only have observer",err)}
 opts.AppOptions=func(bootstrap.Deps)[]appkit.Option{return []appkit.Option{appkit.Security(appkit.SecurityMixed)}}
 bound,err:=withTargetBindings(opts,checks,f)
 if err!=nil{t.Fatal(err)}
 checks[0]=nil
 mod:=appkit.ModuleFunc("shop",func(r *appkit.Registry)error{
   r.MountPublic("POST /submit",http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
    if v,ok:=receipt.From(r.Context());!ok||v!="accepted"{t.Error("missing context")}
    events=append(events,"handler");w.WriteHeader(204)
   }))
   return nil
 })
 app:=appkit.New([]appkit.Module{mod},bound.AppOptions(bootstrap.Deps{})...)
 if err:=app.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 for _,tc:=range []struct{deny,want string;status int}{
    {"","quota,check,handler,observe,after check No Content,release check,after quota No Content,release quota",204},
    {"check","quota,check,after check Forbidden,release check,after quota Forbidden,release quota",403},
    {"quota","quota,after quota Forbidden,release quota",403},
 } {
   events=nil
   r:=httptest.NewRequest("POST","/submit",nil);r.Header.Set("X-Test-Deny",tc.deny)
   w:=httptest.NewRecorder();app.Handler().ServeHTTP(w,r)
   if w.Header().Get("X-Receipt")!="verified"{t.Fatal("missing header")}
   if strings.Join(events,",")!=tc.want||w.Code!=tc.status{t.Fatalf("%s: %v %d",tc.deny,events,w.Code)}
 }
}
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", "./cmd/shop")
	for _, expr := range []string{"var again = withTargetBindings", "func again(){withTargetBindings(opts,checks,f)}"} {
		write(t, dir, "cmd/shop/duplicate.go", []byte("package main\n"+expr))
		if err := Generate(t.Context(), dir, true); err == nil || !strings.Contains(err.Error(), "withTargetBindings") {
			t.Fatalf("double binding %s: %v", expr, err)
		}
	}
	write(t, dir, "cmd/shop/duplicate.go", []byte("package main"))
	write(t, dir, declaration, []byte(strings.Replace(decl, "requestGuard: true", "requestGuard: false", 1)))
	if err := Generate(t.Context(), dir, true); err == nil {
		t.Fatal("entry guard removal missed by drift check")
	}
}

func TestEmbeddedActionMiddleware(t *testing.T) {
	dir := systemFixture(t)
	config := strings.Replace(fleet, "requestGuard: true", `requestGuard: true, http: {default: {contract: ops}}, session: {provider: sessions, policy: opsSession, permissions: ["catalog:read"]}`, 1)
	write(t, dir, declaration, []byte(config))
	write(t, dir, "http/ops.appkit", []byte(`syntax = "v2"
 @server(auth: opsSession)
 service user {
   @middleware(CheckAccess)
   @handler catalog.Detail
   get /detail { id = principal.user_id }
 }`))
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", root)))
	write(t, dir, "cmd/editor/target_test.go", []byte(`package main
 import("context";"testing";"log/slog";"github.com/forgeplex/appkit/httpserver")
 func TestEmbedded(t *testing.T) {
   checks:=targetMiddleware{CheckAccess:func(context.Context,httpserver.AdmissionRequest)(httpserver.Permit,error){return httpserver.Permit{},nil}}
   if app:=newHTTPApp(nil,slog.Default(),nil,checks);app==nil{t.Fatal("missing app")}
   defer func(){ if recover()!="httpserver: missing admission check" {t.Fatal("missing check accepted")} }()
   newHTTPApp(nil,slog.Default(),nil,targetMiddleware{})
 }`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", "./cmd/editor")
}
