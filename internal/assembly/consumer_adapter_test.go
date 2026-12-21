package assembly

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/contracttest"
)

// Exercise the actual typed composition port. A configured optional name is
// mandatory when set. A missing default stays nil, including after projection.
func TestTypedConsumerMethods(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	delete(files, "contract/audit/contract.go")
	const provider = "example.org/audit-contracts"
	files[declaration] = strings.NewReplacer("packages:", "contracts: "+provider+"\npackages:",
		"example.org/catalog/contract/audit", provider+"/audit",
		"nameFrom: AuditName", "nameFrom: AuditName, methods: [Record, Get, Status, Reset]").Replace(files[declaration])
	files["go.mod"] += "\nrequire " + provider + " v0.1.0\n"
	const source = `package audit
 import "context"
 type Request struct{Value string}
 type Result struct{Value string}
 type Service interface{
   Record(context.Context,Request)error
   Get(context.Context,Request)(Result,error)
   Status(context.Context)(Result,error)
   Reset(context.Context)error
   Unselected(context.Context)error
 }
`
	const ports = "internal/module/ports.go"
	files[ports] = strings.Replace(files[ports], `"example.org/catalog/contract/items"`, `"example.org/catalog/contract/items";"example.org/audit-contracts/audit"`, 1)
	files[ports] = strings.Replace(files[ports], "if _,_,err:=m.resolveAudit(r);err!=nil{return nil,err}", `
   dep,ok,err:=m.resolveAudit(r)
   if err!=nil{return nil,err}
   if ok{
    if _,full:=any(dep).(audit.Service);full{panic("recovered full service")}
    c:=context.Background()
    req:=audit.Request{Value:"key"}
    if err:=dep.Record(c,req);err!=nil{return nil,err}
    if val,err:=dep.Get(c,req);err!=nil||val.Value!="key"{panic("get")}
    if val,err:=dep.Status(c);err!=nil||val.Value!="ok"{panic("status")}
    if err:=dep.Reset(c);err!=nil{return nil,err}
   }else if dep!=nil{panic("missing optional became a non-nil adapter")}`, 1)
	files["audit_test.go"] = `package catalog
 import(
   "context"
   "testing"
   "github.com/forgeplex/appkit"
   "github.com/jackc/pgx/v5/pgxpool"
   "example.org/audit-contracts/audit"
 )
 type sink struct{calls string}
 func(s *sink)Record(_ context.Context,r audit.Request)error{s.calls+=r.Value;return nil}
 func(s *sink)Get(_ context.Context,r audit.Request)(audit.Result,error){s.calls+="G";return audit.Result{Value:r.Value},nil}
 func(s *sink)Status(context.Context)(audit.Result,error){s.calls+="S";return audit.Result{Value:"ok"},nil}
 func(s *sink)Reset(context.Context)error{s.calls+="R";return nil}
 func(*sink)Unselected(context.Context)error{panic("unexpected call")}
 func TestSelected(t *testing.T){
  for _,name:=range []string{"","east"}{
   var def,east sink
   app:=appkit.New([]appkit.Module{Module(Options{Pool:new(pgxpool.Pool),AuditName:name})},
    appkit.Remote[audit.Service](func(*appkit.Registry)(audit.Service,error){return &def,nil}),
    appkit.RemoteNamed[audit.Service]("east",func(*appkit.Registry)(audit.Service,error){return &east,nil}),
    appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.GetItem",Audience:"public"}),
    appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed))
   if err:=app.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
   if name=="east"{def,east=east,def}
   if def.calls!="keyGSR"||east.calls!=""{t.Fatalf("name=%q default/selected=%q other=%q",name,def.calls,east.calls)}
  }
 }
`
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	proxy := contracttest.Pin(t, dir, provider, "v0.1.0", map[string]string{"audit/service.go": source})
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
	// The port must not be able to bypass the generated resolver with either
	// a default or a named registry lookup.
	for _, lookup := range []string{"Resolve[audit.Service](r)", "ResolveNamed[audit.Service](r,m.opts.AuditName)"} {
		write(t, dir, ports, []byte(files[ports]+"\nfunc(m *mod) bypass(r *appkit.Registry){_,_=appkit."+lookup+"}\n"))
		if err := Generate(t.Context(), dir, true); err == nil || !strings.Contains(err.Error(), "Resolve") {
			t.Fatalf("undetected lookup: %s: %v", lookup, err)
		}
	}
	write(t, dir, ports, []byte(files[ports]))
	local := strings.TrimSpace(run(t, dir, "env", "GOMODCACHE"))
	proxy += "," + (&url.URL{Scheme: "file", Path: filepath.Join(local, "cache", "download")}).String()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-mod=mod", "-modcacherw", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOENV=off", "GOFLAGS=", "GOPRIVATE=", "GONOPROXY=none", "GOPROXY="+proxy, "GOMODCACHE="+t.TempDir(), "GOSUMDB=off", "GOTOOLCHAIN=local", "GOVCS=*:off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("typed consumer: %v\n%s", err, out)
	}
}

// The provider can add methods without expanding or otherwise changing the
// generated consumer. A context-only method needs no contract DTO import.
func TestSelectedConsumerMethodGrowth(t *testing.T) {
	dir := t.TempDir()
	const mod = "example.org/stock-contracts"
	write(t, dir, declaration, []byte(project+`contracts: example.org/stock-contracts
packages:
- path: example.org/stock-contracts/stock
  consumes: [{type: ServiceV2, field: Stock, methods: [Ping]}]
`))
	write(t, dir, APIFile, []byte(empty))
	cache := contracttest.New(t)
	original := map[string]string{}
	for _, v := range []string{"v1.0.0", "v1.1.0"} {
		write(t, dir, "go.mod", []byte("module example.org/catalog\n\ngo 1.27.4\nrequire "+mod+" "+v+"\n"))
		extra := ""
		if v == "v1.1.0" {
			extra = "Added(context.Context) error"
		}
		cache.Pin(t, dir, mod, v, map[string]string{"stock/service.go": `package stock
import "context"
type ServiceV2 interface {
 Ping(context.Context) error
 Other(context.Context) error
 ` + extra + `
}
`})
		for _, check := range []bool{false, true} {
			if err := Generate(t.Context(), dir, check); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"internal/catalog/service.go", "internal/module/module.go"} {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), "Ping") || (strings.HasSuffix(name, "service.go") && strings.Contains(string(data), mod)) {
				t.Fatalf("incorrect context-only consumer in %s\n%s", name, data)
			}
			if prev, ok := original[name]; ok && prev != string(data) {
				t.Fatalf("new provider method changed %s", name)
			}
			original[name] = string(data)
		}
	}
}
