package acceptance

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/gen/lifecycle"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/scaffold"
	"github.com/forgeplex/appkit/internal/viz"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/ruleset"
)

const frameworkSHA = "0123456789abcdef0123456789abcdef01234567"
const readItem = `version: 1
operations:
  - name: GetItem
    resource: catalog/v1/items
    action: read
    input: {id: path.id}
    output: [id, title]
    permission: catalog:read
`
const createItem = `  - name: CreateItem
    resource: catalog/v1/items
    action: create
    input: {id: body.key, title: body.title, code: query.code}
    output: [id, title]
    permission: catalog:create
    inbox: catalog.item.create.v1
`

// Keep the published examples on the path the actual processes exercise.
func TestApplicationGuide(t *testing.T) {
	data := string(read(t, "../../docs/APPLICATIONS.md"))
	snippets := strings.Split(data, "\x60\x60\x60yaml\n")[1:]
	if len(snippets) != 15 {
		t.Fatalf("expected API, platform dispatch, handshake, dispatch, platform, protocol, domain, system, current query, multi-program, scalar rule, invocation, lifecycle, capability RPC and deployment YAML examples, got %d", len(snippets))
	}
	for i := range snippets {
		var ok bool
		snippets[i], _, ok = strings.Cut(snippets[i], "\x60\x60\x60")
		if !ok {
			t.Fatal("unterminated example")
		}
	}
	split, err := manifest.ParseV2([]byte(snippets[14]))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := assembly.Render(split, nil); err != nil {
		t.Fatalf("deployment: %v", err)
	}
	if _, err := gen.RenderContractSource("contract.yaml", []byte(snippets[13])); err != nil {
		t.Fatalf("capability RPC: %v", err)
	}
	if _, err := lifecycle.Parse([]byte(snippets[12])); err != nil {
		t.Fatal(err)
	}
	capability, err := manifest.ParseV2([]byte(snippets[6] + `  - path: github.com/forgeplex/catalog/contract/catalogv2
    provides:
      - type: ServiceV2
tenant: true
`))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, assembly.APIFile), []byte(snippets[11]))
	write(t, filepath.Join(dir, "contract/catalogv2/contract.yaml"), []byte(snippets[13]))
	if _, err := assembly.Inspect(dir, capability); err != nil {
		t.Fatalf("invocation: %v", err)
	}
	if snippets[0] != readItem+createItem {
		t.Fatal("GUIDE API and executable acceptance use different inputs")
	}
	for i, idx := range []int{6, 7, 9} {
		kind := []string{"domain", "system", "system"}[i]
		p, err := manifest.ParseV2([]byte(snippets[idx]))
		if err != nil || p == nil || p.Kind != kind {
			t.Fatalf("%s declaration: %v", kind, err)
		}
		if (i == 2) != (len(p.Targets) > 0) {
			t.Fatalf("unexpected targets in example %d: %v", idx, p.Targets)
		}
		var api []byte
		if len(p.Targets) > 0 {
			api = []byte(snippets[8])
		}
		if kind == "domain" {
			api = []byte(snippets[0])
			query := strings.Replace(readItem, "output: [id, title]", "output: [id, title, at, amount, sequence, phase]", 1)
			query += "    " + strings.ReplaceAll(strings.TrimSpace(snippets[10]), "\n", "\n    ") + "\n"
			if _, err := assembly.Render(p, []byte(query)); err != nil {
				t.Fatalf("scalar rules: %v", err)
			}
			tenant := *p
			tenant.Tenant = true
			if _, err := assembly.Render(&tenant, []byte(strings.Replace(snippets[5], "operations: []", "operations:\n"+snippets[1], 1))); err != nil {
				t.Fatalf("platform dispatch: %v", err)
			}
			if _, err := assembly.Render(&tenant, []byte(strings.Replace(snippets[5], "operations: []", "operations:\n"+snippets[2], 1))); err != nil {
				t.Fatalf("handshake: %v", err)
			}
			if _, err := assembly.Render(&tenant, []byte(strings.Replace(snippets[5], "operations: []", "operations:\n"+snippets[3], 1))); err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			platform := strings.Replace(snippets[5], "operations: []", "operations:\n"+snippets[4], 1)
			if _, err := assembly.Render(&tenant, []byte(platform)); err != nil {
				t.Fatalf("platform: %v", err)
			}
			if _, err := assembly.Render(p, []byte(snippets[5])); err != nil {
				t.Fatalf("protocol: %v", err)
			}
		}
		if _, err := assembly.Render(p, api); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
}

// Only this synthetic compatibility test uses a local replacement. All child
// builds run with GOWORK=off and the compiled dependency graph is inspected.
func (w *workspace) project(t *testing.T, name string, system, db bool) string {
	return w.scaffoldProject(t, name, system, db, false)
}

// Exercise the independent contract.yaml input on existing applications.
func (w *workspace) scaffoldProject(t *testing.T, name string, system, db, tenant bool) string {
	t.Helper()
	dir := w.newProject(t, name, system, db, tenant)
	if !system {
		if err := os.Remove(filepath.Join(dir, "contract", name+".appkit")); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, assembly.APIFile), []byte("version: 1\noperations: []\n"))
		// Legacy empty catalogs include default permissions. Native domains
		// start empty until the author declares permissions explicitly.
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func (w *workspace) newProject(t *testing.T, name string, system, db, tenant bool) string {
	t.Helper()
	dir := t.TempDir()
	o := scaffold.Options{Name: name, Module: "example.test/" + name, Dir: dir, WorkflowRef: frameworkSHA, NoDatabase: !db && !system, Tenant: tenant}
	generate := scaffold.Domain
	if system {
		generate = scaffold.System
	}
	if err := generate(o, nil); err != nil {
		t.Fatal(err)
	}
	w.goOK(t, dir, nil, "mod", "edit", "-require=github.com/forgeplex/appkit@v0.0.0", "-replace=github.com/forgeplex/appkit="+w.root)
	write(t, filepath.Join(dir, "go.sum"), w.sum)
	return dir
}

func (w *workspace) validate(t *testing.T, dir string) {
	t.Helper()
	w.goOK(t, dir, nil, "mod", "tidy")
	if vs, err := archcheck.Run(dir); err != nil || len(vs) > 0 {
		t.Fatalf("appkit check: %v %v", vs, err)
	}
	cfg, err := archcheck.LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Kind == "domain" {
		if err := ruleset.CheckPinned(dir, "(devel)", frameworkSHA); err != nil {
			t.Fatal(err)
		}
	}
	w.goOK(t, dir, nil, "build", "-mod=readonly", "./...")
	logs := w.goOK(t, dir, nil, "test", "-v", "-count=1", "-mod=readonly", "./...")
	for line := range strings.SplitSeq(string(logs), "\n") {
		if strings.Contains(line, "event evidence") || strings.Contains(line, "attempts/items/events/inbox") || strings.Contains(line, "authorization/inbox attempts/commands") {
			t.Log(strings.TrimSpace(line))
		}
	}
}

func declare(t *testing.T, dir string, edit func(string) string) {
	t.Helper()
	name := filepath.Join(dir, ".appkit.yml")
	data := []byte(edit(string(read(t, name))))
	write(t, name, data)
	if bytes.Contains(data, []byte("kind: domain")) {
		rendered, err := ruleset.RenderApp(data, "(devel)", frameworkSHA)
		if err != nil {
			t.Fatal(err)
		}
		for path, b := range rendered {
			write(t, filepath.Join(dir, path), b)
		}
	}
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
}

func (w *workspace) link(t *testing.T, dir, name, dependency string) {
	t.Helper()
	w.goOK(t, dir, nil, "mod", "edit", "-require=example.test/"+name+"@v0.1.0", "-replace=example.test/"+name+"="+dependency)
}

func TestManagedDomainAndSystem(t *testing.T) {
	if testing.Short() {
		t.Skip("compile independent applications")
	}
	w := newWorkspace(t)
	dir := w.project(t, "catalog", false, false)
	system := w.project(t, "shop", true, false)
	for _, d := range []string{dir, system} {
		w.validate(t, d)
	}
	w.link(t, system, "catalog", dir)
	declare(t, system, func(data string) string {
		return strings.Replace(data, "modules: []", "modules: [{path: example.test/catalog}]", 1)
	})
	main := filepath.Join(system, "cmd/shop/main.go")
	baseline := read(t, main)
	initialAPI := read(t, filepath.Join(dir, assembly.APIFile))
	write(t, filepath.Join(dir, assembly.APIFile), []byte(readItem))
	write(t, filepath.Join(dir, "internal/catalog/usecase_getitem.go"), []byte(`package catalog
import ("context";"sync/atomic")
var Reads atomic.Int64
func(s *Service) getItem(ctx context.Context,in GetItemInput)(GetItemOutput,error){
 Reads.Add(1)
 return GetItemOutput{ID:in.ID,Title:"example"},nil
}
`))
	write(t, filepath.Join(dir, "internal/catalog/usecase_getitem_test.go"), render(t, "managed_read_test.go.tmpl", nil))
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(dir, "internal/catalog/invalid_output.go")
	write(t, private, []byte(`package catalog
var _ = GetItemOutput{Secret:"private"}
`))
	if log, err := w.goCommand(t, dir, nil, "build", "-mod=readonly", "./internal/catalog"); err == nil || !bytes.Contains(log, []byte("unknown field Secret")) {
		t.Fatalf("undeclared field: %v %s", err, log)
	}
	if err := os.Remove(private); err != nil {
		t.Fatal(err)
	}
	w.validate(t, dir)
	w.validate(t, system)
	if !bytes.Equal(baseline, read(t, main)) {
		t.Fatal("new domain operation required system rewiring")
	}
	for _, d := range []string{dir, system} {
		deps := w.goOK(t, d, nil, "list", "-mod=readonly", "-deps", "./cmd/...")
		for _, bad := range []string{"github.com/jackc/pgx", "/appkit/outbox", "/appkit/internal/assembly", "/appkit/internal/cli", "golang.org/x/tools"} {
			if bytes.Contains(deps, []byte(bad)) {
				t.Errorf("unselected dependency %s", bad)
			}
		}
	}
	module := filepath.Join(dir, "internal/module/module.go")
	original := read(t, module)
	bad := bytes.Replace(original, []byte("NewGetItemHandler(opts.Log, svc)"), []byte("NewGetItemHandler(opts.Log, domain.Dependencies{})"), 1)
	if bytes.Equal(original, bad) {
		t.Fatal("fixture did not apply")
	}
	write(t, module, bad)
	if out, err := w.goCommand(t, dir, nil, "build", "-mod=readonly", "./..."); err == nil || !bytes.Contains(out, []byte("cannot use")) || !bytes.Contains(out, []byte("*catalog.Service")) {
		t.Fatalf("expected concrete receiver error: %v %s", err, out)
	}
	if vs, err := archcheck.Run(dir); err != nil || len(vs) == 0 || !strings.Contains(vs[0].Msg, "内容不一致") {
		t.Fatalf("missed changed arguments: %v %v", vs, err)
	}
	write(t, module, original)
	name := filepath.Join(dir, "internal/http/op_getitem.gen.go")
	original = read(t, name)
	for _, replacement := range []string{"svc domain.Store", "svc interface { GetItem(context.Context,domain.GetItemInput)(domain.GetItemOutput,error) }"} {
		changed := bytes.Replace(original, []byte("svc *domain.Service"), []byte(replacement), 1)
		if bytes.Equal(changed, original) {
			t.Fatal("fixture did not apply")
		}
		write(t, name, changed)
		if vs, err := archcheck.Run(dir); err != nil || len(vs) == 0 || vs[0].File != "internal/http/op_getitem.gen.go" {
			t.Fatalf("missed receiver change: %v %v", vs, err)
		}
	}
	write(t, name, original)
	w.validate(t, dir)
	// Change only the declaration and business sources. The consumer must
	// keep building without editing its generated entrypoint.
	api := filepath.Join(dir, assembly.APIFile)
	impl := filepath.Join(dir, "internal/catalog/usecase_getitem.go")
	test := filepath.Join(dir, "internal/catalog/usecase_getitem_test.go")
	regenerate := func() {
		t.Helper()
		if err := assembly.Generate(t.Context(), dir, false); err != nil {
			t.Fatal(err)
		}
		if err := assembly.Generate(t.Context(), dir, true); err != nil {
			t.Fatal(err)
		}
		w.validate(t, dir)
		w.goOK(t, system, nil, "build", "-mod=readonly", "./...")
		if !bytes.Equal(baseline, read(t, main)) {
			t.Fatal("system entrypoint changed")
		}
	}
	for _, change := range [][2]string{{"/v1/items", "/v1/products"}, {"GetItem", "FindItem"}} {
		for _, file := range []string{api, impl, test} {
			data := read(t, file)
			if bytes.Contains(data, []byte(change[0])) {
				write(t, file, bytes.ReplaceAll(data, []byte(change[0]), []byte(change[1])))
			}
		}
		if change[0] == "GetItem" {
			write(t, impl, bytes.ReplaceAll(read(t, impl), []byte("getItem"), []byte("findItem")))
			for _, file := range []*string{&impl, &test} {
				next := strings.Replace(*file, "usecase_getitem", "usecase_finditem", 1)
				if err := os.Rename(*file, next); err != nil {
					t.Fatal(err)
				}
				*file = next
			}
		}
		regenerate()
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("stale GetItem handler: %v", err)
	}
	renamed := filepath.Join(dir, "internal/http/op_finditem.gen.go")
	if _, err := os.Stat(renamed); err != nil {
		t.Fatal(err)
	}
	write(t, api, initialAPI)
	for _, file := range []string{impl, test} {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	regenerate()
	if _, err := os.Stat(renamed); !os.IsNotExist(err) {
		t.Fatalf("stale FindItem handler: %v", err)
	}
}

func TestManagedSQLCAndDelivery(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("requires disposable PostgreSQL and the pinned sqlc cache")
	}
	for name, tenant := range map[string]bool{"tenant": true, "plain": false} {
		t.Run(name, func(t *testing.T) { testDelivery(t, tenant) })
	}
}

func testDelivery(t *testing.T, tenant bool) {
	w := newWorkspace(t)
	dir := w.scaffoldProject(t, "catalog", false, true, tenant)
	system := w.project(t, "shop", true, false)
	w.link(t, system, "catalog", dir)
	declare(t, system, func(data string) string {
		return strings.Replace(data, "modules: []", "modules: [{path: example.test/catalog, postgres: true}]", 1)
	})
	populateManaged(t, dir, false, tenant)
	if tenant {
		declare(t, dir, func(s string) string {
			return s + "\nretention: {outboxDays: 14, inboxDays: 30, completedDays: 14, auditDays: 90, batch: 50}\n"
		})
	}
	// Use the same version as generated Makefiles. The framework CI primes
	// this cache before running the database suite. No candidate script runs.
	cache := strings.TrimSpace(string(w.goOK(t, w.root, nil, "env", "GOMODCACHE")))
	proxy := (&url.URL{Scheme: "file", Path: filepath.Join(cache, "cache", "download")}).String()
	w.goOK(t, dir, []string{"GOPROXY=" + proxy}, "run", "github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0", "generate")
	w.validate(t, dir)
	w.validate(t, system)
	inv, err := viz.ScanEvents(t.Context(), system, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range inv.Entries {
		if e.Kind != "inbox" {
			continue
		}
		if e.Domain != "catalog" || e.Topic != "catalog.item.create.v1" || e.Subscriber != "catalog.CreateItem" ||
			e.InboxID != "catalog.catalog.item.create.v1" || e.Workers != "enabled" || e.Registration != "unknown" || e.Consumed != "unknown" {
			t.Fatalf("unexpected static Inbox evidence: %s", inv.Text())
		}
		found++
	}
	if found != 1 {
		t.Fatalf("want one static Inbox: %s", inv.Text())
	}
	for _, d := range []string{dir, system} {
		deps := w.goOK(t, d, nil, "list", "-mod=readonly", "-deps", "./cmd/...")
		if !bytes.Contains(deps, []byte("github.com/jackc/pgx/v5/pgxpool")) {
			t.Fatal("missing selected Postgres dependency")
		}
		if bytes.Contains(deps, []byte("github.com/forgeplex/appkit/retention\n")) != tenant {
			t.Fatal("retention must only be linked for the opted-in domain and its selected system")
		}
	}
	// Preserve the stock concrete signature and pass a real persistence value.
	// The compiler must reject precisely the substituted receiver.
	module := filepath.Join(dir, "internal/module/module.go")
	original := read(t, module)
	changed := bytes.Replace(original, []byte("NewGetItemHandler(opts.Log, svc)"), []byte("NewGetItemHandler(opts.Log, new(postgres.Store))"), 1)
	if bytes.Equal(changed, original) {
		t.Fatal("receiver fixture did not apply")
	}
	write(t, module, changed)
	diagnostic, err := w.goCommand(t, dir, nil, "build", "-mod=readonly", "./...")
	if err == nil || !bytes.Contains(diagnostic, []byte("cannot use new(postgres.Store)")) || !bytes.Contains(diagnostic, []byte("*catalog.Service")) {
		t.Fatalf("wrong Store diagnostic: %v %s", err, diagnostic)
	}
	write(t, module, original)
	// Deliberately substitute the outer request context while retaining the
	// concrete Service and generated write dispatch. Re-run the same assertions.
	populateManaged(t, dir, true, tenant)
	w.validate(t, dir)
	t.Logf("GOWORK=off, child race=%t, independent domain and system validated", childRace)
}

func populateManaged(t *testing.T, dir string, wrong, tenant bool) {
	t.Helper()
	withNote := strings.Replace(createItem, "input: {id:", "rules: {memo: {optional: true, sensitive: true, max_length: 16}, details: {optional: true, fields: {label: {}}}, tags: {optional: true, items: {}, max_items: 3}, note: {optional: true, enum: [rush]}, rows: {sensitive: true, min_items: 1, max_items: 3, items: {fields: {label: {optional: true, enum: [gift]}}}}}\n    input: {memo: body.private_note, details: body.details, tags: body.tags, rows: body.lines, note: body.comment, id:", 1)
	write(t, filepath.Join(dir, assembly.APIFile), []byte(readItem+withNote))
	ddl := `CREATE SEQUENCE catalog.attempts;
CREATE TABLE catalog.items (id text PRIMARY KEY, title text NOT NULL, attempt bigint DEFAULT nextval('catalog.attempts'));
COMMENT ON TABLE catalog.items IS 'Synthetic items';
`
	fileName := "0002_items.sql"
	if tenant {
		fileName = "0003_items.sql"
		ddl = strings.Replace(ddl, "id text PRIMARY KEY", "tenant_id text NOT NULL DEFAULT catalog.appkit_current_tenant(), id text NOT NULL, PRIMARY KEY(tenant_id,id)", 1) + pgtx.TenantPolicySQL("catalog", "items")
	}
	write(t, filepath.Join(dir, "db/migrations", fileName), []byte(ddl))
	query := `-- name: AddItem :execrows
INSERT INTO catalog.items (id, title) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING;

-- name: GetItem :one
SELECT id, title FROM catalog.items WHERE id = $1;
`
	if tenant {
		query = strings.Replace(query, "ON CONFLICT (id)", "ON CONFLICT (tenant_id,id)", 1)
	}
	write(t, filepath.Join(dir, "db/queries/items.sql"), []byte(query))
	for file, src := range map[string]string{
		"internal/catalog/usecase_getitem.go":         "managed_query.go.tmpl",
		"internal/catalog/usecase_getitem_test.go":    "managed_query_test.go.tmpl",
		"internal/catalog/usecase_createitem.go":      "managed_item.go.tmpl",
		"internal/catalog/usecase_createitem_test.go": "managed_command_test.go.tmpl",
		"internal/catalog/store.go":                   "managed_store.go.tmpl",
		"internal/postgres/item.go":                   "managed_postgres.go.tmpl",
		"cmd/catalogd/delivery_test.go":               "managed_delivery_test.go.tmpl",
	} {
		write(t, filepath.Join(dir, file), render(t, src, struct{ WrongContext, Tenant bool }{wrong, tenant}))
	}
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}

}
