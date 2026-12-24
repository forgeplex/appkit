package assembly

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const fleet = `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop: {mode: postgres, commandFlags: true}
  inventory-cli: {mode: command}
  editor: {mode: embedded, requestGuard: true}
adapters:
  transport: [internal/web]
  storage: [internal/store, internal/localstore]
  sql: [db/ddl]
`

func systemFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, declaration, []byte(fleet))
	write(t, dir, "cmd/shop/program.go", []byte(`package main
import ("context";"flag";"fmt"; "github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func task(fs *flag.FlagSet)func(context.Context,entry.Flags)(bool,error){
 list:=fs.Bool("list",false,"show targets")
 return func(_ context.Context,f entry.Flags)(bool,error){
  if !*list{return false,nil}
  fmt.Println(f.Target,f.ConfigExplicit)
  return true,nil
 }
}
func options(f entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},fmt.Errorf("configuration refused")}
`))
	for _, name := range []string{"editor", "inventory-cli"} {
		write(t, dir, "cmd/"+name+"/program.go", []byte(`package main
import("context";"fmt")
func execute(ctx context.Context,args []string)error{fmt.Println(args);return ctx.Err()}
`))
	}
	write(t, dir, "db/ddl/001.sql", []byte("SELECT 1;"))
	write(t, dir, "internal/web/routes.go", []byte("package web"))
	write(t, dir, "internal/store/tasks.go", []byte("package store"))
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGeneratedSystemPrograms(t *testing.T) {
	dir := systemFixture(t)
	targets := strings.Replace(fleet, "  shop: {mode: postgres, commandFlags: true}", `  shop: {mode: postgres, commandFlags: true, observeResponse: true, exposurePresets: {read: reader}, exposure: {catalog.ReadItem: {audience: user}, catalog.Full: {audience: user}, catalog.Export: {audience: api, provider: primary, scheme: signed, policy: export}}}
  observer: {mode: postgres, observeResponse: true}
  reader: {mode: postgres, exposure: {catalog.ReadItem: {audience: user}, catalog.Export: {audience: api, provider: regional, scheme: signed, policy: export}}}
  worker: {tasks: [catalog.Refresh]}
  plain: {mode: postgres, tasks: []}`, 1)
	write(t, dir, declaration, []byte(targets))
	for _, name := range []string{"observer", "reader", "worker", "plain"} {
		write(t, dir, "cmd/"+name+"/program.go", []byte(`package main
import ("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
func options(entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},nil}
`))
	}
	for _, name := range []string{"shop", "observer"} {
		write(t, dir, "cmd/"+name+"/observer.go", []byte(`package main
 import ("context"; "github.com/forgeplex/appkit/httpserver")
 func observeResponse(context.Context,httpserver.Response){}
 `))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "cmd/worker/background_test.go", []byte(`package main
import(
 "context"
 "net/http"
 "net/http/httptest"
 "testing"
 "github.com/forgeplex/appkit"
 "github.com/forgeplex/appkit/bootstrap"
 "github.com/jackc/pgx/v5/pgxpool"
)
func TestTaskSelectionKeepsDefaultListener(t *testing.T){
    opts:=withTargetBindings(bootstrap.Options{})
    if len(opts.AppOptions(bootstrap.Deps{}))!=0{t.Fatal("minimal must not start workers")}
    for _,registered:=range []bool{false,true}{
      mod:=appkit.ModuleFunc("catalog",func(r *appkit.Registry)error{
          if registered {r.Worker("Refresh",func(context.Context)error{return nil})}
          r.MountPublic("GET /probe", http.NotFoundHandler())
          return nil
      })
      extra:=opts.AppOptions(bootstrap.Deps{Pool:&pgxpool.Pool{}})
      a:=appkit.New([]appkit.Module{mod},append(extra,appkit.Security(appkit.SecurityMixed))...)
      if err:=a.BuildHandlers(t.Context());(err==nil)!=registered{t.Fatal(registered,err)}
      if !registered{continue}
      w:=httptest.NewRecorder()
      a.Handler().ServeHTTP(w,httptest.NewRequest("GET","/healthz",nil))
      if w.Code!=http.StatusOK{t.Fatal(w.Code)}
    }
}
`))
	write(t, dir, "cmd/observer/target_test.go", []byte(`package main
import (
 "testing"
 "github.com/forgeplex/appkit/bootstrap"
 "github.com/jackc/pgx/v5/pgxpool"
)
func TestObserverOnly(t *testing.T){
 opts:=withTargetBindings(bootstrap.Options{})
 for _,deps:=range []bootstrap.Deps{{},{Pool:&pgxpool.Pool{}}}{
  if got:=opts.AppOptions(deps);len(got)!=1{t.Fatalf("observer options = %d",len(got))}
 }
}
`))
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo)))
	write(t, dir, "cmd/shop/target_test.go", []byte(`package main
import (
 "net/http"
 "net/http/httptest"
 "testing"

 "github.com/forgeplex/appkit"
 "github.com/forgeplex/appkit/bootstrap"
 "github.com/jackc/pgx/v5/pgxpool"
)
func TestGeneratedBindings(t *testing.T) {
 m:=appkit.ModuleFunc("catalog",func(r *appkit.Registry)error{
  r.Permissions(appkit.PermissionDecl{Code:"catalog:read",Name:"Read",Category:"catalog"})
  r.MountOperation("ReadItem","GET /read","catalog:read",http.NotFoundHandler())
  r.MountOperation("Export","GET /export","catalog:read",http.NotFoundHandler())
  r.MountOperation("Full","GET /full","catalog:read",http.NotFoundHandler())
  r.MountOperation("Hidden","GET /hidden","catalog:read",http.NotFoundHandler())
  return nil
 })
 calls:=0
 original:=bootstrap.Options{AppOptions:func(bootstrap.Deps)[]appkit.Option{
  calls++
  return []appkit.Option{appkit.Security(appkit.SecurityMixed)}
 }}
 for i,target:=range []string{"all"," read ","catalog,other",""}{
  opts:=withTargetBindings(original,target)
  extra:=opts.AppOptions(bootstrap.Deps{Pool:&pgxpool.Pool{}})
  if calls!=i+1||len(extra)!=3{t.Fatal("expected host options, observer and exposure exactly once")}
  name:="primary"
  if target==" read "{name="regional"}
  provider:=appkit.ModuleFunc(name,func(r *appkit.Registry)error{
    r.AuthScheme(appkit.AuthSchemeDecl{Name:"signed",DisplayName:"Signed",Mechanism:"signed"},func(policy string,next http.Handler)http.Handler{
       return http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.WriteHeader(403)})
    })
    r.AuthPolicies(appkit.AuthPolicyDecl{Scheme:"signed",Code:"export",Name:"Export",Category:"catalog",Scopes:[]string{"catalog:read"}})
    return nil
  })
  a:=appkit.New([]appkit.Module{m,provider},extra...)
  if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
  full:=401
  if target==" read "{full=404}
  for path,want:=range map[string]int{"/read":401,"/full":full,"/export":403,"/hidden":404}{
   rec:=httptest.NewRecorder()
   a.Handler().ServeHTTP(rec,httptest.NewRequest("GET",path,nil))
   if rec.Code!=want{t.Fatal(path,rec.Code)}
  }
 }
 minimal:=withTargetBindings(original,"read").AppOptions(bootstrap.Deps{})
 if calls!=5||len(minimal)!=2{t.Fatal("minimal must retain host options and observer only")}
 a:=appkit.New(nil,minimal...)
 if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 rec:=httptest.NewRecorder()
 a.Handler().ServeHTTP(rec,httptest.NewRequest("GET","/read",nil))
 if rec.Code!=404{t.Fatal(rec.Code)}
}
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-count=1", "-mod=readonly", "./cmd/...")
	bin := filepath.Join(dir, "bin")
	run(t, dir, "build", "-mod=readonly", "-o", bin+"/", "./cmd/...")
	for _, tt := range []struct {
		name, args, want string
		fail             bool
	}{
		{"shop", "-list", "all false", false},
		{"shop", "-list -config conf -target reporting", "reporting true", false},
		{"shop", "-config=", "-config requires", true},
		{"shop", "-minimal", "configuration refused", true},
		{"shop", "bad", "unexpected positional", true},
		{"inventory-cli", "-own arg", "[-own arg]", false},
		{"editor", "-open file", "[-open file]", false},
	} {
		cmd := exec.CommandContext(t.Context(), filepath.Join(bin, tt.name), strings.Fields(tt.args)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if (err != nil) != tt.fail || !strings.Contains(string(out), tt.want) {
			t.Fatalf("%+v: %v %s", tt, err, out)
		}
	}
	deps := run(t, dir, "list", "-mod=readonly", "-deps", "./cmd/inventory-cli")
	if strings.Contains(deps, "pgx") || strings.Contains(deps, "appkit/outbox") {
		t.Fatal("a standalone command imported an unrelated database driver")
	}
}

func TestSystemCapabilityBoundaries(t *testing.T) {
	d := systemFixture(t)
	for _, tc := range []struct{ file, source string }{
		{"cmd/inventory-cli/conf.go", `package main;import b "github.com/forgeplex/appkit/bootstrap";var cfg b.Options`},
		{"cmd/shop/open.go", `package main;import p "github.com/jackc/pgx/v5";var connect=p.Connect`},
		{"cmd/extra/tool.go", "package main\nfunc main(){}"},
		{"cmd/shop/other.go", "package main\nfunc init(){}"},
		{"cmd/shop/other.go", `package main;import x "github.com/forgeplex/appkit/bootstrap/entry";var start=x.Main`},
		{"cmd/shop/other.go", `package main;import x "github.com/forgeplex/appkit/bootstrap";var start=x.Postgres`},
		{"cmd/shop/other.go", `package main;import x "github.com/forgeplex/appkit";var start=x.New`},
		{"cmd/shop/other.go", `package main;func f(){pool.Exec(ctx,"bad")}`},
		{"cmd/inventory-cli/new.go", `package main;import x "github.com/forgeplex/appkit";var start=x.New`},
		{"cmd/shop/test.sql", ""},
		{"internal/web/extra.go", `package web;import h "github.com/forgeplex/appkit/httpserver";var bind=h.Admit`},
		{"internal/web/extra.go", `package web;import h "github.com/forgeplex/appkit/httpserver";var bind=h.ActionMiddleware`},
		{"cmd/shop/extra.go", `package main;import h "github.com/forgeplex/appkit/httpserver";var bind=h.ObserveResponse`},
		{"internal/store/child/extra.go", `package child;var run=pool.Exec`},
		{"internal/store/extra.go", `package store;import t "github.com/forgeplex/appkit/tx";var f=t.With`},
		{"internal/store/extra.go", `package store;import t "github.com/forgeplex/appkit/tx";var f=t.Strip`},
		{"internal/web/extra.go", `package web;var call=pool.QueryRow`},
		{"internal/web/extra.go", `package web;import . "github.com/forgeplex/appkit"`},
		{"internal/web/extra.go", `package web;import "database/sql"`},
		{"internal/extra.go", `package extra;import h "net/http";var f=h.HandleFunc`},
		{"docs/a/go.mod", "module example.org/a\nrequire github.com/forgeplex/appkit v0.21.0\n"},
		{"docs/tool/x.go", `package tool;import _ "github.com/forgeplex/appkit/tx"`},
		{"sdk/tool/x.go", `package tool;import "example.org/shop/internal/store"`},
		{"internal/web/storage.go", `package web;import _ "modernc.org/sqlite"`},
		{"internal/localstore/x.go", `package localstore; import x "database/sql";func run(){x.Open("sqlite","app")}`},
		{"internal/localstore/x.go", `package localstore; import x "database/sql";var conn=x.Open`},
		{"internal/localstore/x.go", `package localstore; import x "database/sql";func run(d string){x.Open(d,"app")}`},
		{"internal/localstore/x.go", `package localstore; import x "database/sql";func run(){x.Open("pgx","app")}`},
		{"internal/web/x.go", `package web;import "github.com/jackc/pgx/v5/pgxpool";var _ *pgxpool.Pool`},
		{"internal/web/x.go", `package web;func reply(){pool.Returning(ctx,"delete from t returning k")}`},
		{"cmd/editor/bypass.go", `package main;import kit "github.com/forgeplex/appkit";var create=kit.New`},
		{"cmd/editor/custom.go", `package main;import h "github.com/forgeplex/appkit/httpserver";var wrap=h.Guarded`},
		{"internal/web/rpc.go", `package web;func serve(r any){r.MountInternalService("POST /private",nil)}`},
		{"internal/web/rpc.go", `package web;import contract "example.org/shop/contract/private";var server=contract.NewHTTPHandlerV2`},
		{"internal/web/rpc.go", `package web;import kit "github.com/forgeplex/appkit";var bind=kit.NewEmbeddedRPC`},
		{"docs/a/main.go", "package main\nfunc main(){}"},
	} {
		write(t, d, tc.file, []byte(tc.source))
		if err := Generate(t.Context(), d, true); err == nil || !strings.Contains(err.Error(), tc.file) {
			t.Fatalf("accepted %s %q: %v", tc.file, tc.source, err)
		}
		if err := os.Remove(filepath.Join(d, tc.file)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(d, "cmd/shop/program.go")); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), d, true); err == nil || !strings.Contains(err.Error(), "program.go") {
		t.Fatal(err)
	}
}

func TestSystemTargetShapeAndRetirement(t *testing.T) {
	for _, bad := range []string{
		strings.Replace(fleet, "shop: {mode", "../shop: {mode", 1),
		strings.Replace(fleet, "inventory-cli: {mode", "shop: {mode", 1),
		strings.Replace(fleet, "mode: postgres", "mode: custom", 1),
		strings.Replace(fleet, "mode: postgres", "mode: command", 1),
		strings.Replace(fleet, "internal/store", "internal/web", 1),
		strings.Replace(fleet, "internal/store", "sdk/app", 1),
		fleet + "  composition: [cmd/inventory-cli]\n",
		strings.Replace(fleet, "internal/store", "internal/../store", 1),
		strings.Replace(fleet, "internal/store", "cmd/undeclared", 1),
		strings.Replace(fleet, "system: shop", "system: missing", 1),
		strings.Replace(fleet, "kind: system", "kind: domain", 1),
		strings.Replace(fleet, "internal/store", "internal/store, internal/store", 1),
	} {
		if _, err := manifest.ParseV2([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	dir := systemFixture(t)
	write(t, dir, declaration, []byte(strings.ReplaceAll(fleet, "inventory-cli", "export-cli")))
	if err := os.Rename(filepath.Join(dir, "cmd/inventory-cli/program.go"), filepath.Join(dir, "cmd/unused.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "cmd/export-cli"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "cmd/unused.go"), filepath.Join(dir, "cmd/export-cli/program.go")); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cmd/inventory-cli/main.go")); !os.IsNotExist(err) {
		t.Fatal("retired entry survived")
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "cmd/export-cli/main.go", []byte("package main\nfunc main(){}"))
	if err := Generate(t.Context(), dir, false); err == nil {
		t.Fatal("overwrote an unowned file")
	}
}

func TestRequestGuardRejectsCommand(t *testing.T) {
	for _, mode := range []string{"command"} {
		dir := systemFixture(t)
		write(t, dir, declaration, []byte(strings.Replace(fleet, "mode: embedded", "mode: "+mode, 1)))
		if err := Generate(t.Context(), dir, false); err == nil || !strings.Contains(err.Error(), "requestGuard") {
			t.Fatalf("%s: %v", mode, err)
		}
	}
}

func TestResponseObservationOnlyForPostgres(t *testing.T) {
	for _, mode := range []string{"embedded", "command"} {
		dir := systemFixture(t)
		write(t, dir, declaration, []byte(strings.Replace(fleet, "mode: "+mode, "mode: "+mode+", observeResponse: true", 1)))
		if err := Generate(t.Context(), dir, false); err == nil || !strings.Contains(err.Error(), "observeResponse") {
			t.Fatalf("%s: %v", mode, err)
		}
	}
}

func TestTargetComposition(t *testing.T) {
	dir := systemFixture(t)
	targets := strings.Replace(fleet, "commandFlags: true}", "commandFlags: true, exposurePresets: {browse: plain}, exposure: {catalog.ReadItem: {audience: user}, shop.ReadItem: {audience: public}, shop.ReadCurrent: {audience: user}}}\n  plain: {mode: postgres, exposure: {catalog.ReadItem: {audience: user}}}", 1)
	targets = strings.Replace(targets, "requestGuard: true}", "requestGuard: true, exposure: {shop.ReadCurrent: {audience: user}}}\n  offline: {mode: embedded, requestGuard: true, exposure: {catalog.ReadItem: {audience: user}}}", 1)
	for _, invalid := range []string{
		strings.Replace(targets, "requestGuard: true, exposure", "requestGuard: false, exposure", 1),
		strings.Replace(targets, "mode: command}", "mode: command, exposure: {shop.ReadItem: {audience: public}}}", 1),
	} {
		if _, err := manifest.ParseV2([]byte(invalid)); err == nil || !strings.Contains(err.Error(), "exposure") {
			t.Fatalf("unbound exposure: %v", err)
		}
	}
	write(t, dir, declaration, []byte(targets))
	write(t, dir, "cmd/offline/program.go", []byte(`package main
    import "context"
    func execute(context.Context,[]string) error{return nil}`))
	write(t, dir, "cmd/offline/target_test.go", []byte(`package main
    import ("testing";"log/slog";"strings";"github.com/forgeplex/appkit")
    func TestUnboundDomain(t *testing.T){
      app:=newHTTPApp(nil,slog.Default(),nil,appkit.Security(appkit.SecurityUserFacing))
      if err:=app.BuildHandlers(t.Context());err==nil||!strings.Contains(err.Error(),"catalog.ReadItem"){t.Fatal(err)}
    }`))
	write(t, dir, "cmd/plain/program.go", []byte(`package main
 import("github.com/forgeplex/appkit/bootstrap";"github.com/forgeplex/appkit/bootstrap/entry")
 func options(entry.Flags)(bootstrap.Options,error){return bootstrap.Options{},nil}
 `))
	const spec = `version: 1
operations:
- name: ReadItem
  resource: shop/v1/items
  action: read
  input: {id: path.id}
  output: [id]
  public: true
- name: ReadCurrent
  resource: shop/v1/session
  action: current
  input: {}
  permission: shop:session
  output: [id]
- name: ReadHidden
  resource: shop/v1/hidden
  action: read
  input: {id: path.id}
  output: [id]
  public: true
`
	for _, bad := range []string{
		strings.Replace(spec, "permission: shop:session", "public: true", 1),
		strings.Replace(spec, "input: {}", "input: {user_id: query.user_id}", 1),
	} {
		write(t, dir, APIFile, []byte(bad))
		if err := Generate(t.Context(), dir, false); err == nil || !strings.Contains(err.Error(), "current") {
			t.Fatalf("invalid current projection: %v", err)
		}
	}
	write(t, dir, APIFile, []byte(spec))
	write(t, dir, "internal/shop/usecase_readcurrent.go", []byte(`package shop
 import "context"
 func(*Service) readCurrent(context.Context,ReadCurrentInput)(ReadCurrentOutput,error){
   return ReadCurrentOutput{ID:"current"},nil
 }`))
	for _, name := range []string{"Item", "Hidden"} {
		write(t, dir, "internal/shop/usecase_read"+strings.ToLower(name)+".go", []byte(strings.ReplaceAll(`package shop
  import "context"
  func(*Service) readNAME(_ context.Context, in ReadNAMEInput)(ReadNAMEOutput,error){
   return ReadNAMEOutput{ID:in.ID},nil
  }`, "NAME", name)))
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo)))
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "cmd/shop/target_test.go", []byte(`package main
 import(
 "testing"
 "errors"
 "net/http"
 "net/http/httptest"
 domain "example.org/shop/internal/shop"
 api "example.org/shop/internal/http"
 "github.com/forgeplex/appkit"
 "github.com/forgeplex/appkit/bootstrap"
 "github.com/jackc/pgx/v5/pgxpool"
 )
 func TestTarget(t *testing.T){
 svc:=new(domain.Service)
 if _,err:=svc.ReadCurrent(t.Context(),domain.ReadCurrentInput{});err==nil{t.Fatal("direct call requires identity")}
 actor:=appkit.Actor{UserID:"user",Perms:[]string{"shop:session"}}
 if out,err:=svc.ReadCurrent(appkit.WithActor(t.Context(),actor),domain.ReadCurrentInput{});err!=nil||out.ID!="current"{t.Fatal(out,err)}
 request:=httptest.NewRequest("GET","/shop/v1/session",nil).WithContext(appkit.WithActor(t.Context(),actor))
 response:=httptest.NewRecorder()
 api.NewReadCurrentHandler(nil,svc).ServeHTTP(response,request)
 if response.Code!=200||response.Header().Get("Cache-Control")!="no-store"{t.Fatal(response.Code,response.Header())}
 var failure error
 original:=bootstrap.Options{Modules:func(bootstrap.Deps)([]appkit.Module,error){
  return []appkit.Module{appkit.ModuleFunc("catalog",func(r *appkit.Registry)error{r.Permissions(appkit.PermissionDecl{Code:"catalog:read",Name:"Read",Category:"catalog"});r.MountOperation("ReadItem","GET /read","catalog:read",http.NotFoundHandler());return nil})},failure
 }}
 opts:=withTargetBindings(original,"all")
 full:=bootstrap.Deps{Pool:&pgxpool.Pool{}}
 subset,err:=withTargetBindings(original,"browse").Modules(full)
 if err!=nil||len(subset)!=1{t.Fatal("unselected composition",err,len(subset))}
 mods,err:=opts.Modules(full)
 if err!=nil||len(mods)!=2{t.Fatal(err,len(mods))}
 a:=appkit.New(mods,append(opts.AppOptions(full),appkit.Security(appkit.SecurityMixed))...)
 if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 for path,want:=range map[string]int{"/shop/v1/items/abc":200,"/shop/v1/hidden/abc":404,"/shop/v1/session":401}{
 rec:=httptest.NewRecorder()
 a.Handler().ServeHTTP(rec,httptest.NewRequest("GET",path,nil))
 if rec.Code!=want{t.Fatal(path,rec.Code,rec.Body.String())}
 }
 if got,err:=opts.Modules(bootstrap.Deps{});err!=nil||len(got)!=1{t.Fatal("minimal",err)}
 failure=errors.New("module unavailable")
 if got,err:=opts.Modules(full);!errors.Is(err,failure)||len(got)!=1{t.Fatal("assembly error",err)}
 if withTargetBindings(bootstrap.Options{},"all").Modules!=nil{t.Fatal("missing factory was hidden")}
 }`))
	write(t, dir, "cmd/editor/target_test.go", []byte(`package main
 import(
 "context"
 "log/slog"
 "net/http"
 "net/http/httptest"
 "testing"
 "github.com/forgeplex/appkit"
 )
 func TestEmbedded(t *testing.T){
 calls:=0
 guard:=func(w http.ResponseWriter,r *http.Request)context.Context{
   calls++
   switch r.Header.Get("Mode"){
   case "reject":w.WriteHeader(429);return nil
   case "missing":return r.Context()
   case "deny":return appkit.WithActor(r.Context(),appkit.Actor{UserID:"user"})
   }
   return appkit.WithActor(r.Context(),appkit.Actor{UserID:"user",Perms:[]string{"shop:session"}})
 }
 modules:=make([]appkit.Module,1,2)
 modules[0]=appkit.ModuleFunc("other",func(*appkit.Registry)error{return nil})
 app:=newHTTPApp(modules,slog.Default(),guard,appkit.Security(appkit.SecurityUserFacing))
 if modules[:2][1]!=nil{t.Fatal("mutated caller modules")}
 if err:=app.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 for i,c:=range []struct{path,mode string; want int}{
 {"/shop/v1/session","reject",429},
 {"/shop/v1/session","missing",401},
 {"/shop/v1/session","deny",403},
 {"/shop/v1/session","allow",200},
 {"/shop/v1/items/abc","allow",404},
 {"/shop/v1/hidden/abc","allow",404},
 }{
 req:=httptest.NewRequest("GET",c.path,nil)
 req.Header.Set("Mode",c.mode)
 rec:=httptest.NewRecorder()
 app.Handler().ServeHTTP(rec,req)
 if rec.Code!=c.want||calls!=i+1{t.Fatal(c,rec.Code,calls,rec.Body.String())}
 }
 }`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", "./cmd/...")
	for _, target := range []string{"plain", "inventory-cli", "offline"} {
		b, err := os.ReadFile(filepath.Join(dir, "cmd", target, "main.go"))
		if err != nil || strings.Contains(string(b), "internal/module") {
			t.Fatal(target, err)
		}
	}
	write(t, dir, declaration, []byte(strings.Replace(targets, "shop.ReadItem", "shop.Unknown", 1)))
	if err := Generate(t.Context(), dir, false); err == nil || !strings.Contains(err.Error(), "shop.Unknown") {
		t.Fatalf("unknown query: %v", err)
	}
}

func TestTargetBusinessBoundary(t *testing.T) {
	p, err := manifest.ParseV2([]byte(fleet))
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{"", `version: 1
operations:
- name: ReadItem
  resource: shop/v1/items
  action: read
  input: {id: path.id}
  output: [id]
  public: true
`} {
		var api []byte
		if spec != "" {
			api = []byte(spec)
		}
		m, err := resolve(p, api)
		if err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"internal/shop/sample.go", "internal/shop/detail/sample.go"} {
			for _, example := range []struct{ src, hint string }{
				{`import clock "time"; var now=clock.Now`, "s.inputs"},
				{`import file "os"; var read=file.ReadFile`, "宿主存储"},
				{`import app "github.com/forgeplex/appkit"; var set=app.WithActor`, "WithActor"},
				{`import h "net/http"; var call=h.Get`, "net/http"},
			} {
				got := inspectSource(m, rel, []byte("package sample\n"+example.src))
				if len(got) == 0 || !strings.Contains(got[0].Message, example.hint) {
					t.Errorf("composition=%t %s %s: %+v", m.Composition, rel, example.hint, got)
				}
			}
			if got := inspectSource(m, rel, []byte(`package sample
import "time"
func before(a,b time.Time)bool{return a.Before(b)}`)); len(got) != 0 {
				t.Fatal(got)
			}
		}
	}
	for _, role := range []string{"composition", "storage", "transport"} {
		for _, dir := range []string{"internal/shop", "internal/shop/nested"} {
			src := strings.Replace(fleet, "adapters:\n", "adapters:\n  composition: ["+dir+"]\n", 1)
			if role != "composition" {
				src = strings.Replace(fleet, role+": [", role+": ["+dir+", ", 1)
			}
			if _, err := manifest.ParseV2([]byte(src)); err == nil || !strings.Contains(err.Error(), "业务") {
				t.Errorf("%s %s: %v", role, dir, err)
			}
		}
	}
}

func TestBusinessTestEvidence(t *testing.T) {
	p, err := manifest.ParseV2([]byte(fleet))
	if err != nil {
		t.Fatal(err)
	}
	m, err := resolve(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	const evidence = "internal/shop/testsupport/trace/log.go"
	if got := inspectSource(m, evidence, []byte(`package trace
 import "os"
 var appendRecord=os.OpenFile`)); len(got) != 0 {
		t.Fatal(got)
	}
	for _, rel := range []string{"internal/shop/create.go", "cmd/shop/server.go", "internal/web/api.go", evidence} {
		got := inspectSource(m, rel, []byte(`package example
  import _ "example.org/shop/internal/shop/testsupport/trace"`))
		if len(got) == 0 || !strings.Contains(got[len(got)-1].Message, "_test.go") {
			t.Fatalf("%s: %+v", rel, got)
		}
	}
	for _, rel := range []string{"internal/shop/testsupport2/log.go", "internal/shop/deeper/testsupport/log.go"} {
		if got := inspectSource(m, rel, []byte(`package trace;import "os";var open=os.Open`)); len(got) == 0 {
			t.Fatal(rel)
		}
	}
	if got := inspectSource(m, evidence, []byte(`package trace;import "time";var now=time.Now`)); len(got) == 0 {
		t.Fatal("test support inherited unrelated privileges")
	}
}

func TestApplicationHasOneRootDeclaration(t *testing.T) {
	dir := systemFixture(t)
	name := "cmd/shop/" + declaration
	write(t, dir, name, []byte(fleet))
	for _, check := range []bool{true, false} {
		if err := Generate(t.Context(), dir, check); err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "applications") {
			t.Fatalf("expected nested application location and guidance (check=%t), got %v", check, err)
		}
	}
	issues := driftIssues(t, dir)
	if len(issues) != 1 || issues[name].Kind != "rule" || issues[name].Line != 1 || !strings.Contains(issues[name].Message, "applications") {
		t.Fatalf("missing guidance in drift report: %#v", issues)
	}
	if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != fleet {
		t.Fatal(err, string(b))
	}
}

func TestSystemGuide(t *testing.T) {
	raw, err := os.ReadFile("../../docs/SYSTEM.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(raw), "```yaml\n")
	data, _, end := strings.Cut(after, "```")
	if !found || !end {
		t.Fatal("missing example")
	}
	v, err := manifest.ParseV2([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Targets) != 3 || len(v.Targets[0].Handlers) != 3 || len(v.Targets[2].Tasks) != 2 {
		t.Fatal(v.Targets)
	}
}
