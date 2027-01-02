package assembly

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/dbaccess"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/google/uuid"
)

const typedProject = project + `packages:
  - path: example.org/catalog/contract/items
    provides: [{type: ServiceV2}]
  - path: example.org/catalog/contract/audit
    consumes: [{type: Service, field: Audit, optional: true, nameFrom: AuditName}]
`

const typedRoutes = `protocols:
  - name: Export
    routes: [{pattern: "GET /catalog/export", public: true}]
`

func typedFixture(t *testing.T) map[string]string {
	t.Helper()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	api := ops + strings.Replace(readOp, "permission: catalog:read", "public: true", 1) + writeOp + typedRoutes + `  - name: Liveness
    routes: [{pattern: "GET /catalog/ping", public: true}]
`
	return map[string]string{
		declaration: typedProject + "settings: true\n", APIFile: api,
		"internal/module/settings/options.go": `package settings
 import (
  options "example.org/catalog/internal/module"
  "github.com/forgeplex/appkit/bootstrap"
 )
 func Load(d bootstrap.Deps)(options.Options,error){return options.Options{},nil}
 `,
		"go.mod":                         fmt.Sprintf("module example.org/catalog\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo),
		"db/migrations/0001_catalog.sql": "SELECT 1;\n",
		"sqlc.yaml":                      "version: \"2\"\nsql: [ {engine: postgresql, schema: db/migrations, queries: db/queries} ]\n",
		"db/queries/read.sql":            "-- name: Read :one\nSELECT 1;\n",
		"contract/audit/contract.go": `package audit
 type Service interface {Record()}
 `,
		"contract/items/contract.go": `package items
 import "time"
 type ServiceV2 interface{Get()string}
 type TimeoutsV2 struct{Default time.Duration}
 type wrapper struct{ServiceV2}
 func(w wrapper)Get()string{return "wrapped "+w.ServiceV2.Get()}
 func WrapServiceV2(s ServiceV2,t TimeoutsV2)ServiceV2{
  if t.Default!=time.Second{panic("missing per-service timeout")}
  return wrapper{s}
 }
 `,
		"internal/catalog/logic.go": `package catalog
 import("context";"github.com/forgeplex/appkit")
 type state struct{}
 type Writes interface{Publish(context.Context,appkit.Event)error}
 func protocolPermissions()[]appkit.PermissionDecl{return nil}
 func(*Service)getItem(_ context.Context,in GetItemInput)(GetItemOutput,error){return GetItemOutput{in.ID,"read"},nil}
 func(*Service)AuthorizeCreateItem(context.Context,CreateItemInput)error{return nil}
 func createItem(_ context.Context,_ CommandScope,in CreateItemInput)(CreateItemOutput,error){return CreateItemOutput{in.ID,in.Title},nil}
 `,
		"internal/module/ports.go": `package module
 import ("context";"io/fs";"net/http";"log/slog";"time"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/outbox";"github.com/jackc/pgx/v5/pgxpool"
 "example.org/catalog/contract/items";domain "example.org/catalog/internal/catalog";api "example.org/catalog/gen/http")
 type Options struct{Log *slog.Logger;Pool *pgxpool.Pool; Bus outbox.Bus;AuditName string;Missing bool;SkipHandler bool;TypedNil bool;Embedded bool;Headless bool;DisableWorkers bool}
 type mod struct{opts Options;migrations fs.FS}
 type adapter struct{}
 func(adapter)Get()string{return "ok"}
 func(m *mod)compose(r *appkit.Registry,e *api.Endpoints,b *providers)error{
  appkit.Provide(r,func(*appkit.Registry)(*domain.Service,error){return &domain.Service{},nil})
  if m.opts.Missing{return nil}
  b.ProvideItemsServiceV2Timeouts.Default=time.Second
  b.ProvideItemsServiceV2=func(r *appkit.Registry)(items.ServiceV2,error){
   if _,_,err:=m.resolveAudit(r);err!=nil{return nil,err}
   return adapter{},nil
  }
  r.Setup(func(context.Context)error{
   s,err:=appkit.Resolve[items.ServiceV2](r)
   if err!=nil{return err}
   if m.opts.TypedNil{e.Export=http.HandlerFunc(nil)}else if !m.opts.SkipHandler{e.Export=http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.Write([]byte(s.Get()))})}
   return nil
  })
  return nil
 }
 `,
		"catalog_test.go": `package catalog
 import ("testing";"strings";"net/http/httptest";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool")
 func TestBindings(t *testing.T){
  pool:=new(pgxpool.Pool)
  build:=func(o Options)(*appkit.App,error){
   a:=appkit.New([]appkit.Module{Module(o)},appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.GetItem",Audience:"public"}),appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed))
   return a,a.BuildHandlers(t.Context())
  }
  for _,tc:=range []struct{o Options;want string}{
    {Options{},"pool required"},{Options{Pool:pool,Missing:true},"missing contract factory"},
    {Options{Pool:pool,TypedNil:true},"missing protocol adapter"},
    {Options{Pool:pool,SkipHandler:true},"missing protocol adapter"},
    {Options{Pool:pool,AuditName:"absent"},"absent"},
  }{if _,err:=build(tc.o);err==nil||!strings.Contains(err.Error(),tc.want){t.Fatalf("wanted %s, got %v",tc.want,err)}}
  a,err:=build(Options{Pool:pool}); if err!=nil{t.Fatal(err)}
  w:=httptest.NewRecorder()
  a.Handler().ServeHTTP(w,httptest.NewRequest("GET","/catalog/ping",nil))
  if w.Code!=204||w.Body.Len()!=0{t.Fatal(w.Code,w.Body.String())}
  for path,want:=range map[string]string{"/catalog/export":"wrapped ok","/catalog/v1/items/a123":"a123"}{
   w:=httptest.NewRecorder()
   a.Handler().ServeHTTP(w,httptest.NewRequest("GET",path,nil))
   if w.Code!=200||!strings.Contains(w.Body.String(),want){t.Fatalf("%s: %d %s",path,w.Code,w.Body.String())}
  }
 }
 `,
	}
}

func TestTypedApplication(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	// A regular Probe operation must not collide with the generated probe.
	for _, name := range []string{APIFile, "internal/catalog/logic.go", "catalog_test.go"} {
		files[name] = strings.NewReplacer("GetItem", "Probe", "getItem", "probe").Replace(files[name])
	}
	const snapshot = "internal/module/snapshots/store.go"
	files[snapshot] = `package snapshots
import (
 "context"
 "github.com/forgeplex/appkit/localstore"
)
func save(ctx context.Context, f *localstore.Files, i localstore.FileIntent) error {
 return f.Apply(ctx, i)
}`
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "./...")

	// The adapter can apply a file intent, but must not commit a transaction.
	write(t, dir, snapshot, []byte(`package snapshots
func finish(tx interface{ Commit() error }) error { return tx.Commit() }`))
	if err := Generate(t.Context(), dir, true); err == nil || !strings.Contains(err.Error(), "Commit") {
		t.Fatalf("missing transaction diagnostic: %v", err)
	}
	write(t, dir, snapshot, []byte(files[snapshot]))

	// An offline command has its own pool and never runs the server's Setup.
	// Both entry points must enforce the same generated layout and current login.
	write(t, dir, declaration, []byte(typedProject+"settings: true\ntenant: true\nsharedTables: [currencies]\n"))
	write(t, dir, "db/migrations/0002_currencies.sql", []byte("CREATE TABLE catalog.currencies (code text PRIMARY KEY);\n"))
	write(t, dir, "internal/module/tenant_test.go", []byte(`package module
 import (
  "os"
  "strings"
  "testing"
  "github.com/forgeplex/appkit"
  "github.com/forgeplex/appkit/apptest/pgtest"
  "example.org/catalog/internal/postgres"
 )
 func TestTenantVerification(t *testing.T) {
  var opts Options
  if err:=opts.verifyTenant(t.Context());err==nil{t.Fatal("accepted a missing pool")}
  ctx,pool:=pgtest.TenantDatabase(t,Schema,os.DirFS("../../db/migrations"),postgres.TenantIsolation())
  opts.Pool=pool
  if err:=opts.verifyTenant(ctx);err!=nil{t.Fatal(err)}
  if _,err:=pool.Exec(ctx,"CREATE TABLE catalog.unprotected (tenant_id text NOT NULL)");err!=nil{t.Fatal(err)}
  if err:=opts.verifyTenant(ctx);err==nil||!strings.Contains(err.Error(),"unprotected"){t.Fatalf("offline: %v",err)}
  app:=appkit.New([]appkit.Module{New(opts,nil)},appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed))
  if err:=app.BuildHandlers(ctx);err==nil||!strings.Contains(err.Error(),"unprotected"){t.Fatalf("setup: %v",err)}
 }
 `))
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "-run", "^TestTenantVerification$", "./internal/module")
}

func TestTypedNonTenantRoleVerification(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	access, err := os.ReadFile("../dbaccess/testdata/access.yaml")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := dbaccess.Parse(bytes.NewReader(access))
	if err != nil {
		t.Fatal(err)
	}
	roleName := "ak_plain_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	customAccess := bytes.ReplaceAll(access, []byte(parsed.Roles.Login.Name), []byte(roleName))

	dir := t.TempDir()
	files := map[string]string{
		declaration: typedProject + "tenant: false\n",
		APIFile:     empty + typedRoutes,
		accessFile:  string(customAccess),
		"go.mod":    fmt.Sprintf("module example.org/catalog\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo),
		"contract/audit/contract.go": `package audit
 type Service interface {Record()}
 `,
		"contract/items/contract.go": `package items
 import "time"
 type ServiceV2 interface{Get()string}
 type TimeoutsV2 struct{Default time.Duration}
 type wrapper struct{ServiceV2}
 func(w wrapper)Get()string{return w.ServiceV2.Get()}
 func WrapServiceV2(s ServiceV2,_ TimeoutsV2)ServiceV2{return wrapper{s}}
 `,
		"internal/catalog/logic.go": `package catalog
 import "github.com/forgeplex/appkit"
 type state struct{}
 func protocolPermissions()[]appkit.PermissionDecl{return nil}
 `,
		"internal/module/ports.go": `package module
 import ("context";"io/fs";"net/http";"log/slog"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/outbox";"github.com/jackc/pgx/v5/pgxpool"
 "example.org/catalog/contract/items";api "example.org/catalog/gen/http")
 type Options struct{Log *slog.Logger;Pool *pgxpool.Pool;Bus outbox.Bus;AuditName string}
 type mod struct{opts Options;migrations fs.FS}
 type adapter struct{}
 func(adapter)Get()string{return "ok"}
 func(m *mod)compose(r *appkit.Registry,e *api.Endpoints,b *providers)error{
  b.ProvideItemsServiceV2=func(*appkit.Registry)(items.ServiceV2,error){return adapter{},nil}
  r.Setup(func(context.Context)error{
   e.Export=http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.Write([]byte("ok"))})
   return nil
  })
  return nil
 }
 `,
		"internal/module/role_test.go": `package module
 import (
  "context"
  "os"
  "strings"
  "testing"
  "time"
  "github.com/forgeplex/appkit"
  "github.com/google/uuid"
  "github.com/jackc/pgx/v5/pgxpool"
 )
 func TestNonTenantRoleVerification(t *testing.T) {
  var opts Options
  if err := opts.verifyRole(t.Context()); err == nil {
   t.Fatal("accepted a missing pool")
  }
  dsn := os.Getenv("TEST_DATABASE_URL")
  if dsn == "" {
   t.Skip("TEST_DATABASE_URL is required for PostgreSQL tests")
  }
  ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
  t.Cleanup(cancel)
  admin, err := pgxpool.New(ctx, dsn)
  if err != nil {
   t.Fatal(err)
  }
  t.Cleanup(admin.Close)

  dbName := "db_" + strings.ReplaceAll(uuid.NewString(), "-", "")
  pass := uuid.NewString()
  const role = "` + roleName + `"
  if _, err := admin.Exec(ctx, "CREATE ROLE "+role+" LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE PASSWORD '"+pass+"'"); err != nil {
   t.Fatal(err)
  }
  t.Cleanup(func() {
   c, stop := context.WithTimeout(context.Background(), 10*time.Second)
   defer stop()
   if _, err := admin.Exec(c, "DROP ROLE "+role); err != nil {
    t.Errorf("role cleanup: %v", err)
   }
  })
  if _, err := admin.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
   t.Fatal(err)
  }
  t.Cleanup(func() {
   c, stop := context.WithTimeout(context.Background(), 10*time.Second)
   defer stop()
   _, _ = admin.Exec(c, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
  })

  adminCfg := admin.Config()
  adminCfg.ConnConfig.Database = dbName
  dbAdmin, err := pgxpool.NewWithConfig(ctx, adminCfg)
  if err != nil {
   t.Fatal(err)
  }
  t.Cleanup(dbAdmin.Close)
  if _, err := dbAdmin.Exec(ctx, "CREATE SCHEMA catalog; CREATE TABLE catalog.items (id text PRIMARY KEY); GRANT USAGE ON SCHEMA catalog TO "+role); err != nil {
   t.Fatal(err)
  }

  // Superuser pool must fail both offline verifyRole and startup BuildHandlers.
  superOpts := Options{Pool: dbAdmin}
  if err := superOpts.verifyRole(ctx); err == nil || !strings.Contains(err.Error(), "BYPASSRLS") {
   t.Fatalf("expected superuser rejection, got %v", err)
  }
  superApp := appkit.New([]appkit.Module{New(superOpts, nil)}, appkit.SkipMigrations(), appkit.Security(appkit.SecurityMixed))
  if err := superApp.BuildHandlers(ctx); err == nil || !strings.Contains(err.Error(), "BYPASSRLS") {
   t.Fatalf("expected setup superuser rejection, got %v", err)
  }

  // Matching low-privilege login role must pass without tenant RLS.
  appCfg := admin.Config()
  appCfg.ConnConfig.Database = dbName
  appCfg.ConnConfig.User = role
  appCfg.ConnConfig.Password = pass
  delete(appCfg.ConnConfig.RuntimeParams, "role")
  appPool, err := pgxpool.NewWithConfig(ctx, appCfg)
  if err != nil {
   t.Fatal(err)
  }
  t.Cleanup(appPool.Close)
  okOpts := Options{Pool: appPool}
  if err := okOpts.verifyRole(ctx); err != nil {
   t.Fatalf("expected verifyRole to pass: %v", err)
  }
  okApp := appkit.New([]appkit.Module{New(okOpts, nil)}, appkit.SkipMigrations(), appkit.Security(appkit.SecurityMixed))
  if err := okApp.BuildHandlers(ctx); err != nil {
   t.Fatalf("expected BuildHandlers to pass: %v", err)
  }
 }
 `,
	}
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	modSrc, err := os.ReadFile(filepath.Join(dir, "internal/module/module.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(modSrc, []byte(`pgtx.VerifyRole(ctx, opts.Pool, Schema, "`+roleName+`")`)) ||
		!bytes.Contains(modSrc, []byte("reg.Setup(m.opts.verifyRole)")) ||
		bytes.Contains(modSrc, []byte("VerifyTenantRLS")) ||
		bytes.Contains(modSrc, []byte("verifyTenant")) {
		t.Fatalf("unexpected generated module.go:\n%s", modSrc)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "-run", "^TestNonTenantRoleVerification$", "./internal/module")
}

func TestTypedNonTenantSharedTablesWithAccess(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[declaration] += "tenant: false\nsharedTables: [items]\n"
	access, err := os.ReadFile("../dbaccess/testdata/access.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files[accessFile] = string(access)
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(dir, "internal/module/module.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(src, []byte("reg.Setup(m.opts.verifyTenant)")) ||
		!bytes.Contains(src, []byte("postgres.TenantIsolation()")) ||
		bytes.Contains(src, []byte("verifyRole")) {
		t.Fatalf("unexpected generated module.go:\n%s", src)
	}
	write(t, dir, "internal/module/layout_test.go", []byte(`package module
import "testing"
func TestLayout(t *testing.T){
 var opts Options
 first:=opts.TenantLayout()
 if len(first.SharedTables)!=1 || first.SharedTables[0]!="items" {t.Fatal(first)}
 first.SharedTables[0]="other"
 if opts.TenantLayout().SharedTables[0]!="items"{t.Fatal("shared mutable layout")}
}
`))
	run(t, dir, "test", "-mod=mod", "-run", "^TestLayout$", "./internal/module")
	run(t, dir, "test", "-mod=mod", "-run", "^$", "./...")
}

func TestTypedNonTenantLivenessOnlyRoleImportsContext(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	access, err := os.ReadFile("../dbaccess/testdata/access.yaml")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := dbaccess.Parse(bytes.NewReader(access))
	if err != nil {
		t.Fatal(err)
	}
	const roleName = "catalog_liveness_app"
	customAccess := bytes.ReplaceAll(access, []byte(parsed.Roles.Login.Name), []byte(roleName))

	dir := t.TempDir()
	files := map[string]string{
		declaration: project + "tenant: false\n",
		APIFile: empty + `protocols:
  - name: Liveness
    routes: [{pattern: "GET /catalog/ping", public: true}]
`,
		accessFile: string(customAccess),
		"go.mod":   fmt.Sprintf("module example.org/catalog\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo),
		"internal/catalog/logic.go": `package catalog
import "github.com/forgeplex/appkit"
type state struct{}
func protocolPermissions() []appkit.PermissionDecl { return nil }
`,
		"internal/module/ports.go": `package module
import (
	"io/fs"
	"log/slog"
	"github.com/forgeplex/appkit"
	"github.com/jackc/pgx/v5/pgxpool"
	api "example.org/catalog/gen/http"
)
type Options struct {
	Log  *slog.Logger
	Pool *pgxpool.Pool
}
type mod struct {
	opts       Options
	migrations fs.FS
}
func (m *mod) compose(_ *appkit.Registry, _ *api.Endpoints) error { return nil }
`,
	}
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	modSrc, err := os.ReadFile(filepath.Join(dir, "internal/module/module.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(modSrc, []byte(`"context"`)) ||
		!bytes.Contains(modSrc, []byte(`func (opts *Options) verifyRole(ctx context.Context) error`)) ||
		!bytes.Contains(modSrc, []byte(`pgtx.VerifyRole(ctx, opts.Pool, Schema, "`+roleName+`")`)) {
		t.Fatalf("unexpected generated liveness-only module.go:\n%s", modSrc)
	}
	run(t, dir, "build", "-mod=mod", "./internal/module")
}

func TestUserProtocolSetup(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	files[APIFile] = strings.Replace(files[APIFile], typedRoutes, strings.Replace(typedRoutes, "public: true", "permission: catalog:create", 1), 1)
	files[APIFile] = strings.Replace(files[APIFile], "name: Liveness\n", "name: Liveness\n    unless: Headless\n", 1)
	files["catalog_test.go"] = `package catalog
 import ("testing";"strings";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool")
 func TestOptionalBindings(t *testing.T){
 for _,selected:=range []bool{false,true}{
 for _,o:=range []Options{{SkipHandler:true},{TypedNil:true},{}}{
  o.Headless=!selected
  o.Pool=new(pgxpool.Pool)
  opts:=[]appkit.Option{appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed)}
  if selected{opts=append(opts,appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.Export",Audience:"user"}))}else{opts=append(opts,appkit.Headless())}
  a:=appkit.New([]appkit.Module{Module(o)},opts...)
  err:=a.BuildHandlers(t.Context())
  if selected&&(o.SkipHandler||o.TypedNil){
   if err==nil||!strings.Contains(err.Error(),"missing protocol adapter Export"){t.Fatalf("missing adapter: %v",err)}
  }else if err!=nil{t.Fatal(err)}
 }
 }
 }`
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", ".")
}

func TestUserProtocolExposure(t *testing.T) {
	api := ops + readOp + strings.Replace(typedRoutes, "public: true", "permission: catalog:export", 1)
	project, err := manifest.ParseV2([]byte(typedProject))
	if err != nil {
		t.Fatal(err)
	}
	files, err := Render(project, []byte(api))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(files["internal/module/module.go"], []byte(`reg.MountUserProtocol("Export", "GET /catalog/export", "catalog:export",`)) {
		t.Fatal("adapter must use the target allowlist")
	}
	for _, bad := range []string{
		strings.Replace(api, "Export", "Export\n    unless: DisableExport", 1),
		strings.Replace(api, "catalog:export}]", "catalog:export}, {pattern: 'GET /catalog/raw', public: true}]", 1),
	} {
		if _, err := Render(project, []byte(bad)); err == nil {
			t.Fatal("ambiguous exposure")
		}
	}
	project.Exposure = map[string]manifest.HTTPExposure{"catalog.Export": {Audience: "service"}}
	if _, err := Render(project, []byte(api)); err == nil {
		t.Fatal("machine identity used for user protocol")
	}
}

func TestTypedProtocolValidation(t *testing.T) {
	p, err := manifest.ParseV2([]byte(typedProject))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ from, to string }{
		{"public: true", "public: false"},
		{"public: true", "public: true, permission: catalog:read"},
		{"public: true", "scheme: signed"},
		{"GET /catalog/export", "/catalog/export"},
		{"GET /catalog/export", "GET /catalog/v1/items/{key}"},
		{"Export", "GetItem"},
		{"Export", "Export\n    when: Enabled"},
		{"Export", "Export\n    unless: enabled"},
		{"public: true", "public: true, undocumented: 1"},
	} {
		api := ops + readOp + strings.Replace(typedRoutes, tc.from, tc.to, 1)
		if _, err := Render(p, []byte(api)); err == nil {
			t.Errorf("accepted %q", tc.to)
		}
	}
	for _, bad := range []string{
		strings.Replace(typedProject, "AuditName", "unexported", 1),
		strings.Replace(typedProject, "nameFrom: AuditName", "nameFrom: AuditName, name: fixed", 1),
		strings.Replace(typedProject, "ServiceV2", "StreamingServiceV2", 1),
	} {
		pp, err := manifest.ParseV2([]byte(bad))
		if err == nil {
			_, err = Render(pp, []byte(empty))
		}
		if err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestTypedCodeOwnership(t *testing.T) {
	p, err := manifest.ParseV2([]byte(typedProject))
	if err != nil {
		t.Fatal(err)
	}
	m, err := resolve(p, []byte(empty+typedRoutes))
	if err != nil {
		t.Fatal(err)
	}
	const ports = "internal/module/ports.go"
	const store = "internal/postgres/internal.go"
	const analytics = "internal/postgres/analytics/report.go"
	const imports = `package module
 import (a "github.com/forgeplex/appkit";pgtx "github.com/forgeplex/appkit/pgtx"; billing "example.org/catalog/contract/audit";items "example.org/catalog/contract/items";q "example.org/catalog/internal/postgres/sqlc")
 `
	for _, tc := range []struct{ file, body string }{
		{ports, "func main(){}"},
		{ports, `import fake "github.com/forgeplex/appkit/apptest"`},
		{ports, `import _ "github.com/forgeplex/appkit/apptest/pgtest"`},
		{ports, "func run(){ bind:=a.RunTenantCommand; _=bind }"},
		{ports, `func setup(){ pgtx.VerifyTenantRLS(ctx,pool,"other") }`},
		{ports, `func setup(){ pgtx.VerifyRole(ctx,pool,"other","app") }`},
		{ports, "func setup(){ reg.MountPublic(path,handler) }"},
		{ports, "func setup(){ a.ResolveOptional[billing.Service](r) }"},
		{ports, "func setup(){ makeHandler:=billing.NewHTTPHandler;makeHandler(service) }"},
		{ports, "func setup(){ items.NewHTTPHandlerV2(service) }"},
		{ports, "func setup(){ a.ProvideValue(r,foreign) }"},
		{ports, "func setup(){ a.Provide(r,func(*a.Registry)(items.ServiceV2,error){return raw,nil}) }"},
		{ports, "func setup(){ a.ProvideContract(r,func(*a.Registry)(billing.Service,error){return raw,nil},w) }"},
		{ports, "func setup(){ b:=a.Resolve[billing.Service];b(r) }"},
		{ports, "func setup(){ items.WrapServiceV2(v,t) }"},
		{ports, "func setup(){ raw:=m.opts.Pool;raw.Exec(ctx,statement) }"},
		{ports, "func setup(){ m.opts.Pool.Query(ctx,statement) }"},
		{store, "func run(){alias:=s.pool;q.New(alias)}"},
		{store, "func run(){db:=executor(ctx,s.pool);db=s.pool;q.New(db)}"},
		{store, "func run(){newQuery:=q.New;newQuery(s.pool)}"},
		{analytics, "type Client struct{conn unrelated};func(c *Client)read(){c.conn.Query(ctx,sql)}"},
		{analytics, "func run(){c.queryer.Query(ctx,sql)}"},
	} {
		issues := inspectSource(m, tc.file, []byte(imports+tc.body))
		if len(issues) == 0 {
			t.Errorf("accepted %s", tc.body)
		}
	}
	for _, body := range []string{
		"func setup(){a.Resolve[items.ServiceV2](r)}",
		"func setup(){m.resolveAudit(r)}",
	} {
		if v := inspectSource(m, ports, []byte(imports+body)); len(v) != 0 {
			t.Errorf("%s: %v", body, v)
		}
	}
}

func TestGeneratedSQLCReceiverOwnership(t *testing.T) {
	p, err := manifest.ParseV2([]byte(project))
	if err != nil {
		t.Fatal(err)
	}
	m, err := resolve(p, []byte(ops+readOp+writeOp))
	if err != nil {
		t.Fatal(err)
	}
	const imports = `package postgres
 import (q "example.org/catalog/internal/postgres/sqlc";"github.com/forgeplex/appkit/pgtx")
 `
	for _, tc := range []struct {
		body    string
		allowed bool
	}{
		{"func(w *Writer)save(){q.New(w.db)}", true},
		{"func(w *Store)save(){q.New(w.db)}", false},
		{"func(w *Writer)save(){if w:=other();w!=nil{q.New(w.db)}}", false},
		{"func(s *Store)readOne(){s.read(ctx,func(tc context.Context,db pgtx.DB)error{q.New(db);return nil})}", true},
		{"func(s *Other)readOne(){s.read(ctx,func(tc context.Context,db pgtx.DB)error{q.New(db);return nil})}", false},
		{"func(s *Store)readOne(){s.read(ctx,func(tc context.Context,db pgtx.DB)error{db=pool;q.New(db);return nil})}", false},
	} {
		v := inspectSource(m, "internal/postgres/items.go", []byte(imports+tc.body))
		if (len(v) == 0) != tc.allowed {
			t.Errorf("%s: %v", tc.body, v)
		}
	}
}

func TestBuiltinWiringIsExact(t *testing.T) {
	p, err := manifest.ParseV2([]byte(typedProject + "builtinPackages: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := resolve(p, []byte(empty+typedRoutes))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rel, dep string
		ok       bool
	}{
		{"builtin/projection/api.go", "projection", true},
		{"builtin/projection/api.go", "projection/model", false},
		{"builtin/projection/api.go", "factory", false},
		{"builtin/projection/other/api.go", "projection", false},
		{"builtin/projection/other/api.go", "projection/other", false},
	} {
		src := []byte("package projection\nimport w \"" + p.Module + "/internal/module/" + tc.dep + "\"\nvar New=w.New\n")
		if vs := inspectSource(m, tc.rel, src); (len(vs) == 0) != tc.ok {
			t.Errorf("%+v %v", tc, vs)
		}
	}
}

func TestSettingsOnlyUsesWiringTypes(t *testing.T) {
	p, err := manifest.ParseV2([]byte(typedProject + "settings: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := resolve(p, []byte(empty+typedRoutes))
	if err != nil {
		t.Fatal(err)
	}
	const file = "internal/module/settings/options.go"
	const header = `package settings
 import (
  app "github.com/forgeplex/appkit/bootstrap"
  wiring "example.org/catalog/internal/module"
 )
 `
	good := header + `
 type local struct{Delivery wiring.DeliveryOptions}
 func Load(d app.Deps)(wiring.Options,error){return wiring.Options{Delivery:wiring.DeliveryOptions{}},nil}
 `
	if problems := inspectSource(m, file, []byte(good)); len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, src := range []string{
		strings.Replace(good, "example.org/catalog/internal/module", "example.org/catalog", 1),
		strings.Replace(good, "internal/module", "internal/module/alternate", 1),
		header + "var build = wiring.New",
		header + "func helper(){ wiring.New(opts,nil) }",
		header + "func Load(d app.Deps){ d.Pool.Ping(ctx) }",
		header + "func Start(){}",
		header + "func helper(){ app.Postgres(opts) }",
	} {
		if len(inspectSource(m, file, []byte(src))) == 0 {
			t.Errorf("accepted %s", src)
		}
	}
	if len(inspectSource(m, "internal/module/settings/more.go", []byte(good))) == 0 {
		t.Fatal("accepted second loader")
	}
}

// Exercise the generated program, including the protocol and the ordinary
// operation in the same module. Headless must not discard event consumers.
func TestEmbeddedOperations(t *testing.T) {
	const protocol = `protocols:
  - name: Export
    unless: Headless
    routes: [{pattern: "GET /catalog/export", public: true}]
  - name: Liveness
    unless: Headless
    routes: [{pattern: "GET /catalog/ping", public: true}]
`
	for _, tc := range []struct {
		name, command, test string
	}{
		{"http", strings.Split(writeOp, "    inbox:")[0], `
 func TestHTTP(t *testing.T){
   missing:=appkit.New([]appkit.Module{Module(Options{Pool:new(pgxpool.Pool),Headless:true,SkipCodec:true})},appkit.Headless(),appkit.SkipMigrations())
   if err:=missing.BuildHandlers(t.Context());err==nil||!strings.Contains(err.Error(),"missing write codec"){t.Fatalf("missing postgres codec: %v",err)}
   for _,o := range []Options{{Embedded:true,Headless:true},{Pool:new(pgxpool.Pool),Headless:true}} {
    a:=appkit.New([]appkit.Module{Module(o)},appkit.Headless(),appkit.SkipMigrations())
    if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
   }
   for _,o:=range []Options{{Embedded:true},{Pool:new(pgxpool.Pool)}}{
    bindings:=[]appkit.OperationBinding{{Operation:"catalog.GetItem",Audience:"public"}}
    if !o.Embedded{bindings=append(bindings,appkit.OperationBinding{Operation:"catalog.CreateItem",Audience:"user"})}
    a:=appkit.New([]appkit.Module{Module(o)},appkit.ExposeOperations(bindings...),appkit.Security(appkit.SecurityMixed),appkit.SkipMigrations())
    if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
    patterns:=map[string]bool{}
    for _,r:= range a.Routes(){patterns[r.Pattern]=true}
    if !patterns["GET /catalog/export"]||!patterns["GET /catalog/v1/items/{id}"]||patterns["POST /catalog/v1/items"]==o.Embedded {t.Fatalf("embedded=%t routes=%v",o.Embedded,patterns)}
   }
   a:=appkit.New([]appkit.Module{Module(Options{Pool:new(pgxpool.Pool)})},appkit.Headless(),appkit.SkipMigrations())
   if err:=a.BuildHandlers(t.Context());err==nil||!strings.Contains(err.Error(),"Headless"){t.Fatalf("exposed HTTP: %v",err)}
 }
`},
		{"inbox", writeOp, `
 type subscriber struct{topics []string}
 func(b *subscriber)Subscribe(topic string,h appkit.EventHandler){b.topics=append(b.topics,topic)}
 func TestInbox(t *testing.T){
   db:=Options{Headless:true,Pool:new(pgxpool.Pool)}
   start:=func(o Options,more ...appkit.Option)error{
    a:=appkit.New([]appkit.Module{Module(o)},append(more,appkit.Headless(),appkit.SkipMigrations())...)
    h,err:=a.Start(t.Context())
    if err!=nil{return err}
    return h.Shutdown(t.Context())
   }
   if err:=start(db);err==nil||!strings.Contains(err.Error(),"catalog.item.create.v1"){t.Fatalf("missing bus: %v",err)}
   b:=new(subscriber)
   if err:=start(Options{Headless:true,Embedded:true},appkit.Bus(b));err==nil||!strings.Contains(err.Error(),"PostgreSQL"){t.Fatalf("database-free inbox: %v",err)}
   if len(b.topics)!=0{t.Fatal("subscription before preflight")}
   disabled:=db
   disabled.DisableWorkers=true
   if err:=start(disabled);err!=nil{t.Fatalf("disabled inbox needs bus: %v",err)}
   if err:=start(disabled,appkit.Bus(b));err!=nil{t.Fatal(err)}
   if err:=start(Options{Embedded:true,Headless:true,DisableWorkers:true});err!=nil{t.Fatalf("disabled embedded inbox: %v",err)}
   if len(b.topics)!=0{t.Fatal("disabled inbox subscribed")}
   httpOnly:=appkit.New([]appkit.Module{Module(Options{Pool:db.Pool,DisableWorkers:true})},
    appkit.ExposeOperations(appkit.OperationBinding{Operation:"catalog.CreateItem",Audience:"user"}),
    appkit.Security(appkit.SecurityMixed),appkit.SkipMigrations())
   if err:=httpOnly.BuildHandlers(t.Context());err!=nil{t.Fatalf("HTTP-only host: %v",err)}
   mounted:=false
   for _,r:=range httpOnly.Routes(){if r.Pattern=="POST /catalog/v1/items"{mounted=true}}
   if !mounted{t.Fatal("disabling the inbox removed the HTTP operation")}
   if err:=start(db,appkit.Bus(b));err!=nil{t.Fatal(err)}
   if len(b.topics)!=1||b.topics[0]!="catalog.item.create.v1"{t.Fatalf("subscriptions: %v",b.topics)}
 }
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := typedFixture(t)
			files[declaration] += "embedded: true\n"
			if tc.name == "http" {
				addWriteCodec(files)
				files["internal/catalog/embedded_test.go"] = `package catalog
 import("testing";"github.com/forgeplex/appkit/apperr")
 func TestUnboundWrite(t *testing.T){
  _,err:=new(Service).CreateItem(t.Context(),CreateItemInput{ID:"x",Title:"x",Code:"ok"})
  if !apperr.Is(err,apperr.CodeUnavailable){t.Fatalf("missing writer: %v",err)}
 }`
			}
			files[APIFile] = ops + strings.Replace(readOp, "permission: catalog:read", "public: true", 1) + tc.command + protocol
			files["catalog_test.go"] += tc.test
			for name, data := range files {
				write(t, dir, name, []byte(data))
			}
			if err := Generate(t.Context(), dir, false); err != nil {
				t.Fatal(err)
			}
			if err := Generate(t.Context(), dir, true); err != nil {
				t.Fatal(err)
			}
			p, err := manifest.ParseV2([]byte(files[declaration]))
			if err != nil {
				t.Fatal(err)
			}
			report, err := Inspect(dir, p)
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{
				"GET /catalog/v1/items/{id}": "public unless=Headless",
				"POST /catalog/v1/items":     "catalog:create challenge=false unless=Headless unless=Embedded",
			} {
				if got := report.Access[key].Policy; got != want {
					t.Fatalf("%s policy = %q, want %q", key, got, want)
				}
			}
			if tc.name == "inbox" && report.Access["inbox catalog.item.create.v1"].Policy != "POST /catalog/v1/items" {
				t.Fatal("inbox must be independent of HTTP exclusions")
			}
			run(t, dir, "test", "-mod=mod", "./...")
		})
	}
}

func TestGeneratedJob(t *testing.T) {
	const tasks = `jobs:
 - {name: Reconcile, intervalSeconds: 10, timeoutSeconds: 3, backoffSeconds: 5, maxAttempts: 4}
`
	for _, bad := range []string{strings.Replace(tasks, "10", "0", 1), strings.Replace(tasks, "Reconcile", "invalid", 1), strings.Replace(tasks, "maxAttempts: 4", "maxAttempts: 0", 1), tasks + strings.TrimPrefix(tasks, "jobs:\n")} {
		if _, err := manifest.ParseV2([]byte(project + bad)); err == nil {
			t.Fatal(bad)
		}
	}
	files := typedFixture(t)
	files[declaration] += tasks
	const ports = "internal/module/ports.go"
	files[ports] = strings.Replace(files[ports], "type Options struct{", "type Options struct{LockPool *pgxpool.Pool;", 1)
	const fixture = "catalog_test.go"
	files[fixture] = strings.Replace(files[fixture], "a,err:=build(Options{Pool:pool});", `
 small,err:=pgxpool.New(t.Context(),"postgres://localhost/example?pool_max_conns=1&pool_min_conns=0")
 if err!=nil{t.Fatal(err)}
 defer small.Close()
 if _,err=build(Options{Pool:pool,LockPool:small});err==nil||!strings.Contains(err.Error(),"invalid managed task configuration"){t.Fatalf("invalid lock pool ignored: %v",err)}
 if _,err=build(Options{Pool:small,LockPool:pool});err!=nil{t.Fatalf("dedicated lock pool: %v",err)}
 if _,err=build(Options{Pool:small});err==nil{t.Fatal("shared pool capacity not checked")}
 if _,err=build(Options{Pool:small,DisableWorkers:true});err!=nil{t.Fatalf("disabled scheduler: %v",err)}
 a,err:=build(Options{Pool:pool});`, 1)
	files["catalog_test.go"] = strings.Replace(files["catalog_test.go"], "pool:=new(pgxpool.Pool)", `pool,err:=pgxpool.New(t.Context(),"postgres://localhost/example?pool_max_conns=2&pool_min_conns=0");if err!=nil{t.Fatal(err)};defer pool.Close()`, 1)
	files["internal/catalog/reconcile.go"] = `package catalog
 import "context"
 func(s *Service)NextReconcile(ctx context.Context)(*JobWork,error){
  phases:=[]JobPhase{JobReady,JobChecking,JobComplete,JobDead}
  _=JobExecution{Phase:phases[0]}
  return nil,ctx.Err()
 }`
	d := t.TempDir()
	for name, data := range files {
		write(t, d, name, []byte(data))
	}
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), d, check); err != nil {
			t.Fatal(err)
		}
	}
	run(t, d, "test", "-mod=mod", "./...")
}

func TestProtocolRequiresMethodAndSinglePath(t *testing.T) {
	p, err := manifest.ParseV2([]byte(typedProject))
	if err != nil {
		t.Fatal(err)
	}
	const spec = `protocols:
  - name: Stream
    routes:
      - {pattern: "%s", internal: true}
      - {pattern: "POST /stream/{id}/close", internal: true}
`
	render := func(pattern string) (map[string][]byte, error) {
		return Render(p, []byte(ops+readOp+fmt.Sprintf(spec, pattern)))
	}
	for _, pattern := range []string{"/stream", "/stream/", "POST /stream/", "GET /stream/{id}/", "POST /stream/./open", "POST /stream/{rest...}"} {
		if _, err := render(pattern); err == nil || !strings.Contains(err.Error(), pattern) {
			t.Errorf("expected rejection with route %q, got %v", pattern, err)
		}
	}
	files, err := render("GET /stream/{id}")
	if err != nil {
		t.Fatal(err)
	}
	module := string(files["internal/module/module.go"])
	for _, pattern := range []string{"GET /stream/{id}", "POST /stream/{id}/close"} {
		if !strings.Contains(module, `MountInternalService("`+pattern+`"`) {
			t.Errorf("missing explicit service binding %q", pattern)
		}
	}
}

func TestLivenessIsFixed(t *testing.T) {
	p, err := manifest.ParseV2([]byte(typedProject))
	if err != nil {
		t.Fatal(err)
	}
	const live = `protocols:
  - name: Liveness
    routes: [{pattern: "GET /catalog/ping", public: true}]
`
	for _, change := range [][2]string{{"GET", "POST"}, {"catalog/ping", "orders/ping"}, {"public: true", "permission: catalog:read"}, {"Liveness", "Liveness\n    unless: Custom"}, {"public: true}", "public: true}, {pattern: 'GET /catalog/extra', public: true}"}} {
		if _, err := Render(p, []byte(ops+readOp+strings.Replace(live, change[0], change[1], 1))); err == nil || !strings.Contains(err.Error(), "Liveness") {
			t.Fatalf("%v: %v", change, err)
		}
	}
}

func TestLivenessOnly(t *testing.T)  { testProbe(t, false) }
func TestReadinessOnly(t *testing.T) { testProbe(t, true) }
func testProbe(t *testing.T, ready bool) {
	d := t.TempDir()
	files := typedFixture(t)
	files[declaration] = project
	delete(files, "internal/module/settings/options.go")
	files[APIFile] = empty + `protocols:
  - name: Liveness
    unless: Headless
    routes: [{pattern: "GET /catalog/ping", public: true}]
`
	files["internal/catalog/logic.go"] = `package catalog
 import "github.com/forgeplex/appkit"
 type state struct{}
 func protocolPermissions()[]appkit.PermissionDecl{return nil}
 `
	files["internal/module/ports.go"] = `package module
 import ("io/fs";"log/slog";"github.com/forgeplex/appkit/outbox";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool"
 "example.org/catalog/internal/catalog";api "example.org/catalog/gen/http")
 type Options struct{Log *slog.Logger;Pool *pgxpool.Pool;Bus outbox.Bus;Headless bool}
 type mod struct{opts Options;migrations fs.FS}
 func(m *mod)compose(r *appkit.Registry,e *api.Endpoints)error{
  appkit.Provide(r,func(*appkit.Registry)(*catalog.Service,error){return &catalog.Service{},nil})
  return nil
 }
 `
	files["catalog_test.go"] = `package catalog
 import ("testing";"net/http/httptest";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool")
 func TestProbe(t *testing.T) {
  for headless,want:=range map[bool]int{false:204,true:404}{
   a:=appkit.New([]appkit.Module{Module(Options{Pool:new(pgxpool.Pool),Headless:headless})},appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed))
   if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
   w:=httptest.NewRecorder()
   a.Handler().ServeHTTP(w,httptest.NewRequest("GET","/catalog/ping",nil))
   if w.Code!=want{t.Fatal(headless,w.Code,w.Body.String())}
  }
 }
 `
	if ready {
		files[APIFile] = strings.Replace(files[APIFile], "Liveness", "Readiness", 1)
		files["internal/catalog/check.go"] = `package catalog
 import("context";"errors";"sync/atomic")
 var Down atomic.Bool
 func(*Service)Ping(context.Context)error{
  if Down.Load(){return errors.New("private store details")}
  return nil
 }`
		files["readiness_test.go"] = `package catalog
 import("testing";"strings";"net/http/httptest";"github.com/forgeplex/appkit";"github.com/jackc/pgx/v5/pgxpool";domain "example.org/catalog/internal/catalog")
 func TestReadiness(t *testing.T){
  a:=appkit.New([]appkit.Module{Module(Options{Pool:new(pgxpool.Pool)})},appkit.SkipMigrations(),appkit.Security(appkit.SecurityMixed))
  if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
  defer domain.Down.Store(false)
  for _,want:=range []int{204,503,204}{
   domain.Down.Store(want==503)
   w:=httptest.NewRecorder()
   a.Handler().ServeHTTP(w,httptest.NewRequest("GET","/catalog/ping",nil))
   if w.Code!=want||strings.Contains(w.Body.String(),"private store details"){t.Fatal(w.Code,w.Body.String())}
   if want==503&&w.Header().Get("Content-Type")!="application/problem+json"{t.Fatal(w.Header())}
  }
 }`
	}
	for name, data := range files {
		write(t, d, name, []byte(data))
	}
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	run(t, d, "test", "-mod=mod", "./...")
}

func TestNoHandwrittenProbe(t *testing.T) {
	p, err := manifest.ParseV2([]byte(project))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Ping", "Other"} {
		if _, err := Render(p, []byte(empty+"protocols:\n  - name: "+name+"\n    routes: [{pattern: 'GET /catalog/ping', public: true}]\n")); err == nil {
			t.Fatal(name)
		}
	}
}

func TestDefaultProbe(t *testing.T) {
	for _, pg := range []bool{true, false} {
		p, err := manifest.ParseV2([]byte(strings.Replace(project, "postgres: true", fmt.Sprintf("postgres: %t", pg), 1)))
		if err != nil {
			t.Fatal(err)
		}
		files, err := Render(p, []byte(empty))
		if err != nil {
			t.Fatal(err)
		}
		mod := string(files["internal/module/module.go"])
		handler := string(files["gen/http/handler.gen.go"])
		if strings.Contains(mod, "api.ReadinessPattern") != pg || strings.Contains(mod, "api.LivenessPattern") == pg || strings.Contains(handler, "svc.Ping(") != pg || strings.Contains(handler, "type Endpoints") {
			t.Fatal(mod, handler)
		}
	}
}

func TestManagedWriteCodec(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	addWriteCodec(files)
	files["catalog_test.go"] = strings.Replace(files["catalog_test.go"], "a,err:=build(Options{Pool:pool});", `
 if _,err:=build(Options{Pool:pool,SkipCodec:true});err==nil||!strings.Contains(err.Error(),"missing write codec"){t.Fatal(err)}
 a,err:=build(Options{Pool:pool});`, 1)
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "./...")
	for _, spec := range []string{ops + readOp + typedRoutes, ops + readOp + writeOp} {
		write(t, dir, APIFile, []byte(spec))
		write(t, dir, declaration, []byte(project+"writeCodec: true\n"))
		if err := Generate(t.Context(), dir, false); err == nil || !strings.Contains(err.Error(), "writeCodec") {
			t.Fatalf("inapplicable codec: %v", err)
		}
	}
}

func addWriteCodec(files map[string]string) {
	files[declaration] += "writeCodec: true\n"
	files["internal/postgres/codec.go"] = `package postgres
 type WriteCodec struct { Version int }
 func (w *Writer) Version() int {return w.codec.Version}
 `
	const ports = "internal/module/ports.go"
	files[ports] = strings.NewReplacer(
		`import ("context"`, `import ("example.org/catalog/internal/postgres";"context"`,
		"type Options struct{", "type Options struct{SkipCodec bool;",
		"type mod struct{", "type mod struct{writeCodec *postgres.WriteCodec;",
		"appkit.Provide(r,", `if !m.opts.SkipCodec&&!m.opts.Embedded{m.writeCodec=&postgres.WriteCodec{Version:1}}
  appkit.Provide(r,`,
	).Replace(files[ports])
}

func TestTenantBatchAdapter(t *testing.T) {
	dir := t.TempDir()
	files := typedFixture(t)
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	file := filepath.Join(dir, "internal/postgres/store.go")
	for _, enabled := range []bool{false, true, false} {
		cfg := files[declaration] + "tenant: true\n"
		if enabled {
			cfg += "tenantBatch: true\n"
		}
		write(t, dir, declaration, []byte(cfg))
		write(t, dir, "internal/postgres/ownership.go", []byte(`package postgres
 import "context"
 func authorizeTenantWrite(context.Context,string)error{return context.Canceled}
 `))
		for _, check := range []bool{false, true} {
			if err := Generate(t.Context(), dir, check); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"func scheduledTenantBatch(", "pgtx.ScheduledTenantBatch(", "pgtx.WithinTenantBatch("} {
			if strings.Contains(string(data), want) != enabled {
				t.Fatalf("batch=%t: %s", enabled, want)
			}
		}
		if enabled {
			run(t, dir, "test", "-mod=mod", "./internal/postgres")
		}
	}
}
