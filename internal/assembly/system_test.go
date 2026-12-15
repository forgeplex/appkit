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
targets:
  - {name: shop, mode: postgres, tasks: true}
  - {name: inventory-cli, mode: command}
  - {name: editor, mode: embedded, requestGuard: true}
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
	targets := strings.Replace(fleet, "  - {name: shop, mode: postgres, tasks: true}", `  - {name: shop, mode: postgres, tasks: true, observeResponse: true, exposure: {catalog.ReadItem: {audience: user}}}
  - {name: observer, mode: postgres, observeResponse: true}
  - {name: reader, mode: postgres, exposure: {catalog.ReadItem: {audience: user}}}
  - {name: plain, mode: postgres}`, 1)
	write(t, dir, declaration, []byte(targets))
	for _, name := range []string{"observer", "reader", "plain"} {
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
  r.MountOperation("Hidden","GET /hidden","catalog:read",http.NotFoundHandler())
  return nil
 })
 calls:=0
 original:=bootstrap.Options{AppOptions:func(bootstrap.Deps)[]appkit.Option{
  calls++
  return []appkit.Option{appkit.Security(appkit.SecurityMixed)}
 }}
 for i:=1;i<=2;i++{
  opts:=withTargetBindings(original)
  extra:=opts.AppOptions(bootstrap.Deps{Pool:&pgxpool.Pool{}})
  if calls!=i||len(extra)!=3{t.Fatal("expected host options, observer and exposure exactly once")}
  a:=appkit.New([]appkit.Module{m},extra...)
  if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
  for path,want:=range map[string]int{"/read":401,"/hidden":404}{
   rec:=httptest.NewRecorder()
   a.Handler().ServeHTTP(rec,httptest.NewRequest("GET",path,nil))
   if rec.Code!=want{t.Fatal(path,rec.Code)}
  }
 }
 minimal:=withTargetBindings(original).AppOptions(bootstrap.Deps{})
 if calls!=3||len(minimal)!=2{t.Fatal("minimal must retain host options and observer only")}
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
		strings.Replace(fleet, "shop, mode", "../shop, mode", 1),
		strings.Replace(fleet, "inventory-cli, mode", "shop, mode", 1),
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

func TestRequestGuardOnlyForEmbeddedTarget(t *testing.T) {
	for _, mode := range []string{"postgres", "command"} {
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
