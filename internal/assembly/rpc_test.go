package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

const rpcProject = project + `packages:
  - path: example.org/catalog/contract/greet
    provides: [{type: Service}]
`
const rpcSource = `version: 1
package: greet
system: catalog
methods:
  - {name: Ping, path: /internal/greet/ping, internalRPC: service, doc: Ping}
  - {name: Scoped, path: /internal/greet/scoped, internalRPC: tenant, doc: Scoped}
  - {name: Local, path: /internal/greet/local, doc: Local}
`

func TestPublishedRPC(t *testing.T) {
	t.Run("v1", func(t *testing.T) { testPublishedRPC(t, false) })
	t.Run("v2", func(t *testing.T) { testPublishedRPC(t, true) })
}

func testPublishedRPC(t *testing.T, v2 bool) {
	d := t.TempDir()
	files := typedFixture(t)
	delete(files, "internal/module/settings/options.go")
	files[declaration] = rpcProject + "embedded: true\n"
	files[APIFile] = empty
	files["contract/greet/contract.yaml"] = rpcSource
	files["internal/catalog/logic.go"] = `package catalog
 import "github.com/forgeplex/appkit"
 type state struct{}
 func protocolPermissions()[]appkit.PermissionDecl{return nil}
 `
	files["internal/module/ports.go"] = `package module
 import ("io/fs";"log/slog";"context";"github.com/forgeplex/appkit/outbox";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool"
 "example.org/catalog/internal/catalog";"example.org/catalog/contract/greet";api "example.org/catalog/internal/http")
 type Options struct{Log *slog.Logger;Pool *pgxpool.Pool;Bus outbox.Bus;Missing,Embedded,Headless bool;RPCMux *appkit.EmbeddedRPC}
 type mod struct{opts Options;migrations fs.FS}
 type server struct{}
 func(server)Ping(context.Context)error{return nil}
 func(server)Scoped(context.Context)error{return nil}
 func(server)Local(context.Context)error{panic("unexpected dispatch")}
 func(m *mod)compose(r *appkit.Registry,e *api.Endpoints,b *providers)error{
  appkit.Provide(r,func(*appkit.Registry)(*catalog.Service,error){return &catalog.Service{},nil})
  if !m.opts.Missing{b.ProvideGreetService=func(*appkit.Registry)(greet.Service,error){return server{},nil}}
  return nil
 }
 `
	files["catalog_test.go"] = `package catalog
 import ("net/http";"testing";"context";"net/http/httptest";"crypto/ed25519";"github.com/forgeplex/appkit/authn";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool")
 func TestCall(t *testing.T) {
  pub,priv,err:=ed25519.GenerateKey(nil)
  if err!=nil{t.Fatal(err)}
  allow:=func(context.Context,appkit.ServicePrincipal,authn.ServiceDelegation)error{return nil}
  v,err:=authn.NewServiceVerifier(authn.ServiceVerifierOptions{AuthorizeDelegation:allow,Audience:"catalog",Issuers:map[string]authn.ServiceIssuer{"services":{Keys:map[string]ed25519.PublicKey{"k1":pub},Subjects:[]string{"caller"}}}})
  if err!=nil{t.Fatal(err)}
  s,err:=authn.NewServiceSigner(authn.ServiceSignerOptions{AuthorizeDelegation:allow,Issuer:"services",Subject:"caller",KeyID:"k1",Key:priv})
  if err!=nil{t.Fatal(err)}
  for _,o:=range []Options{{Headless:true,Embedded:true},{Headless:true,Pool:new(pgxpool.Pool)}}{
   headless:=appkit.New([]appkit.Module{Module(o)},appkit.Headless(),appkit.SkipMigrations())
   if err:=headless.BuildHandlers(t.Context());err!=nil{t.Fatal("internal RPC exposed in Headless mode",err)}
  }
  build:=func(missing bool)(*appkit.App,error){
   a:=appkit.New([]appkit.Module{Module(Options{Pool:new(pgxpool.Pool),Missing:missing})},appkit.SkipMigrations(),appkit.Security(appkit.SecurityInternalService),appkit.Middleware(v.Middleware))
   return a,a.BuildHandlers(t.Context())
  }
  if _,err:=build(true);err==nil{t.Fatal("missing service")}
  a,err:=build(false);if err!=nil{t.Fatal(err)}
  mux,err:=appkit.NewEmbeddedRPC(v.Middleware);if err!=nil{t.Fatal(err)}
  split:=func(o Options)error{
   a:=appkit.New([]appkit.Module{Module(o)},appkit.Headless(),appkit.SkipMigrations())
   return a.BuildHandlers(t.Context())
  }
  if err:=split(Options{Embedded:true,Headless:true,RPCMux:mux});err==nil{t.Fatal("accepted conflicting target")}
  opts:=Options{Embedded:true,RPCMux:mux}
  for range 2{
   if _,err:=appkit.InspectDependencies([]appkit.Module{Module(opts)},appkit.Headless());err!=nil{t.Fatal(err)}
  }
  if err:=split(opts);err!=nil{t.Fatal(err)}
  rec:=httptest.NewRecorder()
  mux.ServeHTTP(rec,httptest.NewRequest("POST","/internal/greet/ping",nil))
  if rec.Code!=401{t.Fatal("unverified embedded request",rec.Code)}
  for _,handler:=range []http.Handler{a.Handler(),mux}{
  for _,tc:=range []struct{path string;auth bool;tenant string;want int}{
   {"ping",false,"",401},{"ping",true,"",200},{"local",true,"",404},
   {"scoped",true,"",403},{"scoped",true,"owner",200},
   {"scoped?tenant_id=owner&tenant_id=other",true,"owner",403},
   {"scoped?tenant=other",true,"owner",403},{"scoped?tenant=%ZZ",true,"owner",403},
  }{
   w:=httptest.NewRecorder()
   r:=httptest.NewRequest("POST","/internal/greet/"+tc.path,nil)
   r=r.WithContext(appkit.WithServicePrincipal(r.Context(),appkit.ServicePrincipal{Subject:"unverified"}))
   if tc.auth{
    token,err:=s.Sign(t.Context(),"catalog",authn.ServiceDelegation{TenantID:tc.tenant})
    if err!=nil{t.Fatal(err)}
    r.Header.Set(authn.HeaderServiceAuthorization,"Bearer "+token)
   }
   handler.ServeHTTP(w,r)
   if w.Code!=tc.want{t.Fatal(tc.path,w.Code,w.Body.String())}
  }
  }
 }
 `
	if v2 {
		files[declaration] = strings.Replace(files[declaration], "type: Service", "type: ServiceV2", 1)
		files["contract/greet/contract.yaml"] = strings.NewReplacer("version: 1", "version: 2", "{name:", "{kind: unary, name:").Replace(rpcSource)
		files["internal/module/ports.go"] = strings.NewReplacer("ProvideGreetService", "ProvideGreetServiceV2", "greet.Service", "greet.ServiceV2").Replace(files["internal/module/ports.go"])
	}
	for name, data := range files {
		write(t, d, name, []byte(data))
	}
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), d, true); err != nil {
		t.Fatal(err)
	}
	p, err := manifest.ParseV2([]byte(files[declaration]))
	if err != nil {
		t.Fatal(err)
	}
	report, err := Inspect(d, p)
	if err != nil {
		t.Fatal(err)
	}
	for path, policy := range map[string]string{"ping": "internal", "scoped": "internal tenant"} {
		key := "POST /internal/greet/" + path
		if got := report.Access[key].Policy; got != policy+" unless=Headless target=RPCMux|Registry generated=rpc" {
			t.Fatalf("%s access: %q", key, got)
		}
	}
	docs := string(report.Files["api/http.gen.md"])
	if !strings.Contains(docs, "host `RPCMux`") || !strings.Contains(docs, "does not disable the host listener") {
		t.Fatal(docs)
	}
	c, adapters, sites, err := InspectDeclarations(d, p)
	if err != nil || len(sites) != 0 || c.RPCBindings != 2 || c.AdapterBindings != 0 || len(adapters) != 0 {
		t.Fatal(c, err)
	}
	run(t, d, "test", "-mod=mod", "./...")

	// An RPC-only target must not inherit unrelated HTTP bindings.
	write(t, d, APIFile, []byte(ops+strings.Replace(readOp, "permission: catalog:read", "public: true", 1)+`protocols:
  - name: Liveness
    unless: Headless
    routes: [{pattern: "GET /catalog/ping", public: true}]
`))
	mixed, err := Inspect(d, p)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"GET /catalog/v1/items/{id}": "public unless=Headless unless=RPCMux",
		"GET /catalog/ping":          "public unless=Headless unless=RPCMux generated=liveness",
	} {
		if got := mixed.Access[key].Policy; got != want {
			t.Fatal(key, got)
		}
	}
	docs = string(mixed.Files["api/http.gen.md"])
	if !strings.Contains(docs, "HTTP disabled by `Headless` or `RPCMux`") || !strings.Contains(docs, "Disabled by `RPCMux`") {
		t.Fatal(docs)
	}
}
func TestPublishedRPCBindings(t *testing.T) {
	for _, kind := range []string{"server_stream", "bidi_stream"} {
		src := strings.NewReplacer("version: 1", "version: 2", "{name:", "{kind: "+kind+", name:").Replace(rpcSource)
		if _, err := gen.RenderPublishedPackage("contract.yaml", []byte(src), "greet"); err == nil || !strings.Contains(err.Error(), "internalRPC") {
			t.Errorf("kind=%s: %v", kind, err)
		}
	}
	for _, tc := range []struct{ project, api, source string }{
		{project, empty, rpcSource},
		{rpcProject, empty, strings.Replace(rpcSource, "internalRPC: service", "internalRPC: public", 1)},
		{strings.Replace(rpcProject, "type: Service", "type: Service, name: remote", 1), empty, rpcSource},
		{rpcProject, empty, strings.Replace(rpcSource, "version: 1", "version: 1\nmode: inprocess", 1)},
		{rpcProject, empty + strings.Replace(typedRoutes, "GET /catalog/export", "POST /internal/greet/ping", 1), rpcSource},
	} {
		d := t.TempDir()
		write(t, d, declaration, []byte(tc.project))
		write(t, d, APIFile, []byte(tc.api))
		write(t, d, "contract/greet/contract.yaml", []byte(tc.source))
		if _, err := Plan(t.Context(), d); err == nil {
			t.Fatal("accepted", tc)
		}
	}
}

func TestWithoutHTTPPostgresContracts(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[declaration] = typedProject + "  - path: example.org/catalog/contract/greet\n    provides: [{type: Service}]\nsettings: true\n"
	files["contract/greet/contract.yaml"] = rpcSource
	const ports = "internal/module/ports.go"
	files[ports] = strings.NewReplacer(
		"Embedded bool;Headless bool;", "",
		"import (", `import ("example.org/catalog/contract/greet";`,
		"b.ProvideItemsServiceV2Timeouts.Default", `b.ProvideGreetService=func(*appkit.Registry)(greet.Service,error){return adapter{},nil}
 b.ProvideItemsServiceV2Timeouts.Default`).Replace(files[ports]) + `
 func(adapter)Ping(context.Context)error{return nil}
 func(adapter)Scoped(context.Context)error{return nil}
 func(adapter)Local(context.Context)error{return nil}
 `
	files["catalog_test.go"] = `package catalog
 import("context";"testing";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool";"example.org/catalog/contract/greet")
 func TestHeadless(t *testing.T){
 var bound bool
 use:=appkit.ModuleFunc("consumer",func(r *appkit.Registry)error{
  appkit.DeclareDependency[greet.Service](r,appkit.Dependency{})
  r.Setup(func(ctx context.Context)error{
   s,e:=appkit.Resolve[greet.Service](r);if e!=nil{return e}
   bound=true
   return s.Ping(ctx)
  })
  return nil
 })
 start:=func(o Options,hide bool)error{
  var m appkit.Module=Module(o)
  if hide{m=appkit.WithoutHTTP(m)}
  a:=appkit.New([]appkit.Module{m,use},appkit.Headless(),appkit.SkipMigrations())
  if err:=a.BuildHandlers(t.Context());err!=nil{return err}
  if a.Handler()!=nil||len(a.Routes())!=0{t.Fatal("HTTP routes survived")}
  return nil
 }
 pool:=new(pgxpool.Pool)
 valid:=Options{Pool:pool,DisableWorkers:true}
 if err:=start(valid,false);err==nil{t.Fatal("unwrapped HTTP routes accepted")}
 for _,o:=range []Options{{DisableWorkers:true},{Pool:pool,Missing:true,DisableWorkers:true}}{
  if err:=start(o,true);err==nil{t.Fatalf("accepted %+v",o)}
 }
 bound=false
 if err:=start(valid,true);err!=nil||!bound{t.Fatal("missing local contract",err)}
 }
 `
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
	run(t, dir, "test", "-mod=mod", "./...")
}
