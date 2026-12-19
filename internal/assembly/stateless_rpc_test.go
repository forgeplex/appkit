package assembly

import (
	"strings"
	"testing"
)

func TestStatelessPublishedRPC(t *testing.T) {
	d := t.TempDir()
	decl := strings.NewReplacer("postgres: true", "postgres: false", "type: Service", "type: ServiceV2").Replace(rpcProject)
	source := strings.NewReplacer("version: 1", "version: 2", "{name:", "{kind: unary, name:").Replace(rpcSource)
	const ports = "internal/module/ports.go"
	files := map[string]string{
		declaration: decl, APIFile: empty,
		"go.mod":                       typedFixture(t)["go.mod"],
		"contract/greet/contract.yaml": source,
		"internal/catalog/logic.go": `package catalog
 import ("context"; "github.com/forgeplex/appkit")
 type state struct{}
 func protocolPermissions()[]appkit.PermissionDecl{return nil}
 func(*Service)Ping(context.Context)error{return nil}
 func(*Service)Scoped(context.Context)error{return nil}
 func(*Service)Local(context.Context)error{panic("unexpected dispatch")}
 `,
		ports: `package module
 import ("github.com/forgeplex/appkit";"example.org/catalog/internal/catalog";"example.org/catalog/contract/greet"; api "example.org/catalog/internal/http")
 func (m *mod)compose(r *appkit.Registry,_ *api.Endpoints,b *providers) error{
  b.ProvideGreetServiceV2=func(*appkit.Registry)(greet.ServiceV2,error){return &catalog.Service{},nil}
  return nil
 }
 `,
		"catalog_test.go": `package catalog
 import ("net/http/httptest";"testing";"crypto/ed25519";"github.com/forgeplex/appkit/authn";"github.com/forgeplex/appkit")
 func TestCall(t *testing.T){
  pub,priv,err:=ed25519.GenerateKey(nil)
  if err!=nil{t.Fatal(err)}
  v,err:=authn.NewServiceVerifier(authn.ServiceVerifierOptions{Audience:"catalog",Issuers:map[string]authn.ServiceIssuer{"services":{Keys:map[string]ed25519.PublicKey{"k1":pub},Subjects:[]string{"caller"}}}})
  if err!=nil{t.Fatal(err)}
  signer,err:=authn.NewServiceSigner(authn.ServiceSignerOptions{Issuer:"services",Subject:"caller",KeyID:"k1",Key:priv})
  if err!=nil{t.Fatal(err)}
  token,err:=signer.Sign(t.Context(),"catalog",authn.ServiceDelegation{})
  if err!=nil{t.Fatal(err)}
  modules:=[]appkit.Module{Module(Options{})}
  if appkit.New(modules).BuildHandlers(t.Context())==nil{t.Fatal("missing security mode accepted")}
  a:=appkit.New([]appkit.Module{Module(Options{})},appkit.Security(appkit.SecurityInternalService),appkit.Middleware(v.Middleware))
  if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
  for _,tc:=range []struct{path,token string;want int}{
    {"ping","",401},{"ping",token,200},{"scoped",token,403},{"local",token,404},
  }{
   w:=httptest.NewRecorder()
   r:=httptest.NewRequest("POST","/internal/greet/"+tc.path,nil)
   if tc.token!=""{r.Header.Set(authn.HeaderServiceAuthorization,"Bearer "+tc.token)}
   a.Handler().ServeHTTP(w,r)
   if w.Code!=tc.want{t.Fatal(tc.path,w.Code,w.Body.String())}
  }
 }
 `,
	}
	for name, data := range files {
		write(t, d, name, []byte(data))
	}
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), d, check); err != nil {
			t.Fatal(err)
		}
	}
	run(t, d, "test", "-mod=mod", "./...")
	deps := run(t, d, "list", "-mod=readonly", "-deps", "./cmd/catalogd")
	for _, pkg := range []string{"github.com/jackc/pgx", "github.com/forgeplex/appkit/outbox"} {
		if strings.Contains(deps, pkg) {
			t.Fatal("stateless target imported", pkg)
		}
	}
	// Exercise the actual wiring file. The module root and nested imports
	// must both be rejected before ordinary typed ports grant exceptions.
	for _, pkg := range []string{
		"github.com/jackc/pgx/v5",
		"github.com/jackc/pgx/v5/pgxpool",
		"github.com/jackc/pgx/v5/pgconn",
		"github.com/forgeplex/appkit/outbox",
		"github.com/forgeplex/appkit/pgtx",
		"github.com/forgeplex/appkit/job/batch",
		"github.com/forgeplex/appkit/idem",
	} {
		src := strings.Replace(files[ports], "import (", "import (_ \""+pkg+"\";", 1)
		write(t, d, ports, []byte(src))
		if err := Generate(t.Context(), d, true); err == nil || !strings.Contains(err.Error(), ports) || !strings.Contains(err.Error(), "无库 RPC 域不能引入持久化适配器 "+pkg) {
			t.Fatalf("storage check for %s: %v", pkg, err)
		}
	}
	write(t, d, ports, []byte(files[ports]))
	if err := Generate(t.Context(), d, true); err != nil {
		t.Fatal(err)
	}
	for _, api := range []string{ops + writeOp, empty + typedRoutes} {
		write(t, d, APIFile, []byte(api))
		if _, err := Plan(t.Context(), d); err == nil || !strings.Contains(err.Error(), "需要 postgres") {
			t.Fatalf("unexpected guard for %s: %v", api, err)
		}
	}
}
