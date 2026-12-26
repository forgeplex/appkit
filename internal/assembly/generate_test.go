package assembly

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/dbaccess"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/retention"
	"github.com/forgeplex/appkit/internal/workspace"
)

const project = `version: 2
kind: domain
domain: catalog
module: example.org/catalog
postgres: true
`
const empty = "version: 1\noperations: []\n"
const readOp = `  - name: GetItem
    resource: catalog/v1/items
    action: read
    input: {id: path.id}
    output: [id, title]
    permission: catalog:read
`
const writeOp = `  - name: CreateItem
    resource: catalog/v1/items
    action: create
    input: {id: body.key, title: body.title, code: query.code}
    output: [id, title]
    permission: catalog:create
    inbox: catalog.item.create.v1
`
const ops = "version: 1\noperations:\n"

func TestTenantLoginComesFromAccessContract(t *testing.T) {
	d := t.TempDir()
	write(t, d, declaration, []byte(project+"tenant: true\n"))
	write(t, d, APIFile, []byte(empty))
	plan, err := Plan(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	access, err := os.ReadFile("../dbaccess/testdata/access.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write(t, d, accessFile, access)
	if _, err := workspace.Apply(t.Context(), d, plan); err == nil {
		t.Fatal("stale plan accepted a new login contract")
	}
	m, err := dbaccess.Parse(bytes.NewReader(access))
	if err != nil {
		t.Fatal(err)
	}
	for _, login := range []string{m.Roles.Login.Name, "catalog_app", ""} {
		if login == "" {
			if err := os.Remove(filepath.Join(d, accessFile)); err != nil {
				t.Fatal(err)
			}
		} else {
			write(t, d, accessFile, bytes.ReplaceAll(access, []byte(m.Roles.Login.Name), []byte(login)))
		}
		if err := Generate(t.Context(), d, true); err == nil {
			t.Fatal("stale module accepted")
		}
		if err := Generate(t.Context(), d, false); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(d, "internal/module/module.go"))
		if err != nil || !bytes.Contains(got, []byte(`pgtx.TenantTarget("`+login+`")`)) {
			t.Fatalf("missing login %q: %v", login, err)
		}
	}
	write(t, d, accessFile, []byte("broken"))
	if err := Generate(t.Context(), d, false); err == nil || !strings.Contains(err.Error(), accessFile) {
		t.Fatalf("invalid contract: %v", err)
	}
}

func TestNonTenantLoginComesFromAccessContract(t *testing.T) {
	access, err := os.ReadFile("../dbaccess/testdata/access.yaml")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := dbaccess.Parse(bytes.NewReader(access))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		decl string
	}{
		{name: "omitted-tenant", decl: project},
		{name: "explicit-tenant-false", decl: project + "tenant: false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			write(t, d, declaration, []byte(tc.decl))
			write(t, d, APIFile, []byte(empty))

			// Plan created before db/access.yaml exists must be rejected if the
			// access contract is added concurrently.
			plan, err := Plan(t.Context(), d)
			if err != nil {
				t.Fatal(err)
			}
			write(t, d, accessFile, access)
			if _, err := workspace.Apply(t.Context(), d, plan); err == nil {
				t.Fatal("stale plan accepted a new login contract")
			}

			for _, login := range []string{parsed.Roles.Login.Name, "catalog_app", ""} {
				if login == "" {
					if err := os.Remove(filepath.Join(d, accessFile)); err != nil {
						t.Fatal(err)
					}
				} else {
					write(t, d, accessFile, bytes.ReplaceAll(access, []byte(parsed.Roles.Login.Name), []byte(login)))
				}
				if err := Generate(t.Context(), d, true); err == nil {
					t.Fatal("stale module accepted")
				}
				if err := Generate(t.Context(), d, false); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(d, "internal/module/module.go"))
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(got, []byte("VerifyTenantRLS")) || bytes.Contains(got, []byte("TenantIsolation")) {
					t.Fatalf("non-tenant module must not call tenant verification:\n%s", got)
				}
				wantCall := `pgtx.VerifyRole(ctx, opts.Pool, Schema, "` + login + `")`
				if login == "" {
					if bytes.Contains(got, []byte("VerifyRole")) {
						t.Fatalf("module without db/access.yaml should not call VerifyRole:\n%s", got)
					}
				} else if !bytes.Contains(got, []byte(wantCall)) {
					t.Fatalf("missing %s:\n%s", wantCall, got)
				}
			}

			write(t, d, accessFile, []byte("broken"))
			if err := Generate(t.Context(), d, false); err == nil || !strings.Contains(err.Error(), accessFile) {
				t.Fatalf("invalid contract: %v", err)
			}
		})
	}
}

func TestScopeIsDerivedFromTarget(t *testing.T) {
	for _, tenant := range []bool{false, true} {
		p, err := manifest.ParseV2([]byte(project))
		if err != nil {
			t.Fatal(err)
		}
		p.Tenant = tenant
		for _, op := range []string{readOp, writeOp, strings.Replace(readOp, "permission: catalog:read", "public: true", 1)} {
			files, err := Render(p, []byte(ops+op))
			if err != nil {
				t.Fatal(err)
			}
			var scope, key, inbox bool
			for file, b := range files {
				if strings.HasPrefix(file, "gen/http/") {
					scope = scope || bytes.Contains(b, []byte("appkit.RequireVerifiedTenant"))
					key = key || bytes.Contains(b, []byte("idem.CheckOperationKey"))
				}
				inbox = inbox || bytes.Contains(b, []byte("verified delivery tenant required"))
			}
			if scope != (tenant && !strings.Contains(op, "public: true")) || key != (op == writeOp) || inbox != (tenant && op == writeOp) {
				t.Errorf("tenant=%v op=%s scope=%v key=%v inbox=%v", tenant, op, scope, key, inbox)
			}
		}
	}
}

func TestRejectAmbiguousAPI(t *testing.T) {
	p, err := manifest.ParseV2([]byte(project))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{
		{"action: read", "method: GET"}, {"catalog:read", "other:read"}, {"permission: catalog:read", "public: false"},
		{"permission: catalog:read", "public: true\n    challenge: true"}, {"name: GetItem", "name: Ping"},
		{"version: 1", "version: 2"}, {"id: path.id", "id: query.id"}, {"path.id", "body.id"},
		{"id: path.id", "id: path.id, ref: path.id"}, {"id: path.id", "id: path.id, id: query.other"},
		{"[id, title]", "[id,id]"}, {"[id, title]", "[item_id, item_i_d]"}, {"[id, title]", "[]"},
		{"v1/items", "items"}, {"action: read", "action: create"}, {"action: create", "action: read"}, {"action: read", "idempotency: none"}, {"action: read", ""}, {"query.code", "bad.foo"},
		{"action: create", "success: 204"}, {"permission: catalog:create", "public: true"}, {"inbox:", "other:"},
		{"action: read", "action: Read"}, {"id: path.id", "bad-name: path.id"}, {"id: path.id", "id: path.id, title: query.#"},
	} {
		input := strings.Replace(ops+readOp+writeOp, tc[0], tc[1], 1)
		if _, err := Render(p, []byte(input)); err == nil {
			t.Errorf("accepted %v", tc)
		}
	}
	for _, extra := range []string{readOp, strings.ReplaceAll(readOp, "GetItem", "ReadItem"), "---\nversion: 1\noperations: []", "  - name: Missing\n"} {
		if _, err := Render(p, []byte(ops+readOp+extra)); err == nil {
			t.Errorf("accepted %q", extra)
		}
	}
	p.Postgres = false
	if _, err := Render(p, []byte(ops+writeOp)); err == nil {
		t.Fatal("accepted write without postgres")
	}
}

func TestRetentionAppendsOnce(t *testing.T) {
	d := t.TempDir()
	access, err := os.ReadFile("../dbaccess/testdata/access.yaml")
	if err != nil {
		t.Fatal(err)
	}
	login, err := dbaccess.Parse(bytes.NewReader(access))
	if err != nil {
		t.Fatal(err)
	}
	write(t, d, accessFile, access)
	write(t, d, APIFile, []byte(empty))
	const dir = "db/migrations/"
	const suffix = "0008" + retention.MigrationSuffix
	const policy = "retention: {outboxDays: 8, batch: 12}\n"
	write(t, d, dir+"0007_existing.sql", []byte("SELECT 1;"))
	for _, c := range []string{policy, strings.Replace(policy, "8", "9", 1), "", policy} {
		write(t, d, declaration, []byte(project+"tenant: true\n"+c))
		if err := Generate(t.Context(), d, false); err != nil {
			t.Fatal(err)
		}
		if err := Generate(t.Context(), d, true); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(d, dir, suffix))
		module, readErr := os.ReadFile(filepath.Join(d, "internal/module/module.go"))
		if readErr != nil || !bytes.Contains(module, []byte(`pgtx.TenantTarget("`+login.Roles.Login.Name+`")`)) ||
			bytes.Contains(module, []byte("retention.Register(")) != (c != "") {
			t.Fatalf("policy %q must preserve login and select only its own worker: %v", c, readErr)
		}
		if err != nil || string(got) != retention.MigrationSQL("catalog") {
			t.Fatal("changed migration", err)
		}
		entries, err := os.ReadDir(filepath.Join(d, dir))
		if err != nil || len(entries) != 2 {
			t.Fatal("unexpected migration count", err)
		}
	}
	write(t, d, dir+suffix, []byte("SELECT 1;"))
	if err := Generate(t.Context(), d, false); err == nil || !strings.Contains(err.Error(), "拒绝覆盖") {
		t.Fatal(err)
	}
	for _, decl := range []string{
		strings.Replace(project, "postgres: true", "postgres: false", 1) + policy,
		"version: 2\nkind: system\nsystem: shop\nmodule: example.org/shop\n" + policy,
		project + "retention: {batch: 501}\n", project + "retention: {auditDays: -1}\n",
		project + "retention: {deleteOnPublish: true}\n",
	} {
		if _, err := manifest.ParseV2([]byte(decl)); err == nil {
			t.Fatal("invalid policy accepted", decl)
		}
	}
}

func TestEditCycle(t *testing.T) {
	d := t.TempDir()
	other := t.TempDir()
	write(t, d, declaration, []byte(project))
	write(t, other, declaration, []byte(project))
	p, err := manifest.ParseV2([]byte(project))
	if err != nil {
		t.Fatal(err)
	}
	render := func(d, data string) map[string][]byte {
		t.Helper()
		write(t, d, APIFile, []byte(data))
		if err := Generate(t.Context(), d, false); err != nil {
			t.Fatal(err)
		}
		if err := Generate(t.Context(), d, true); err != nil {
			t.Fatal(err)
		}
		r, err := Inspect(d, p)
		if err != nil || len(r.Problems) > 0 {
			t.Fatal(err, r.Problems)
		}
		if doc := r.Files["api/http.gen.md"]; !bytes.HasSuffix(doc, []byte("\n")) || bytes.HasSuffix(doc, []byte("\n\n")) {
			t.Error("HTTP reference must have one terminating newline")
		}
		return r.Files
	}
	generate := func(data string) map[string][]byte {
		t.Helper()
		start := time.Now()
		a := render(d, data)
		first := time.Since(start)
		start = time.Now()
		b := render(other, data)
		t.Logf("managed files=%d, generate + check: %s / %s", len(a), first, time.Since(start))
		if !maps.EqualFunc(a, b, bytes.Equal) {
			t.Fatal("independent edit sequences diverged")
		}
		return a
	}
	initial := generate(empty)
	add := generate(ops + readOp + writeOp)
	const module = "internal/module/module.go"
	for k, b := range initial {
		if k != "contract/catalog/catalog.gen.go" && k != module && k != "internal/catalog/permission.go" && k != "api/http.gen.md" && !bytes.Equal(b, add[k]) {
			t.Errorf("unexpected churn: %s", k)
		}
	}
	for _, expr := range []string{"reg.MountOperation(", "outbox.InboxWithTransactor(opts.Pool, txr, Schema,", "idem.Operation("} {
		if !bytes.Contains(add[module], []byte(expr)) {
			t.Errorf("missing %s", expr)
		}
	}
	prepare := bytes.Index(add[module], []byte("inbox.PrepareCreateItem(ctx, svc, evt)"))
	if prepare < 0 || prepare >= bytes.Index(add[module], []byte("outbox.InboxWithTransactor(")) {
		t.Fatal("Inbox authorization must precede starting the transaction")
	}
	if !maps.EqualFunc(add, generate(ops+writeOp+readOp), bytes.Equal) {
		t.Fatal("declaration order changed files")
	}
	updated := strings.Replace(readOp, "title", "label", 1)
	mod := generate(ops + updated + writeOp)
	for k, v := range add {
		if k == "gen/dto/dto.gen.go" {
			_, before, _ := bytes.Cut(v, []byte("type GetItemOutput"))
			_, after, _ := bytes.Cut(mod[k], []byte("type GetItemOutput"))
			if !bytes.Contains(before, []byte("Title string")) || !bytes.Equal(bytes.ReplaceAll(bytes.ReplaceAll(before, []byte("Title"), []byte("Label")), []byte("title"), []byte("label")), after) {
				t.Errorf("unexpected DTO change in %s", k)
			}
			continue
		}
		if k != "contract/api/service.gen.go" && k != "contract/api/openapi.yaml" && k != "api/http.gen.md" && k != "gen/http/ops.gen.go" && !bytes.Equal(v, mod[k]) {
			t.Errorf("mapping change touched %s", k)
		}
	}
	renamed := generate(ops + strings.Replace(updated, "GetItem", "FetchItem", 1) + writeOp)
	for _, name := range []string{"internal/catalog/ops.gen.go", "gen/http/ops.gen.go", "gen/dto/dto.gen.go"} {
		if bytes.Contains(renamed[name], []byte("GetItem")) || !bytes.Contains(renamed[name], []byte("FetchItem")) {
			t.Errorf("stale %s", name)
		}
	}
	if !maps.EqualFunc(initial, generate(empty), bytes.Equal) {
		t.Fatal("removal left files or changed baseline")
	}
}

func TestOwnershipAndNoClobber(t *testing.T) {
	for _, tc := range []struct{ path, src, why string }{
		{"cmd/other/main.go", "package main\nfunc main(){}", "第二个 main"},
		{"gen/http/new.go", "package http\nfunc NewRoute(){}", "受管目录"},
		{"internal/module/middleware.go", "package module\nfunc AddMiddleware(){}", "受管目录"},
		{"gen/http/fake.go", header + "package http", "受管目录"},
		{"internal/catalog/fake.go", header + "package catalog", "生成标记"},
		{"internal/catalog/init.go", "package catalog\nfunc init(){}", "禁止手写 init"},
		{"internal/catalog/aggregate/item/other.go", "package item", "缺少聚合构造入口"},
		{"internal/catalog/aggregate/item/aggregate.go", "package item; type entity struct{ID string}", "聚合状态必须私有"},
		{"internal/catalog/aggregate/item/aggregate.go", "package item; func Bypass(){}", "构造入口只允许"},
		{"internal/postgres/state.go", `package postgres;import a "github.com/forgeplex/appkit/audit";var f=a.Advance`, "状态持久化"},
		{"internal/catalog/file.go", `package catalog;import o "os";var f=o.WriteFile`, "存储端口"},
		{"internal/catalog/loop.go", `package catalog;func run(){go run()}`, "宿主调度"},
		{"internal/catalog/loop.go", `package catalog;import t "time";var f=t.NewTicker`, "宿主调度"},
		{"internal/catalog/clock.go", `package catalog;import t "time";var f=t.Now`, "s.inputs"},
		{"internal/catalog/random.go", `package catalog;import r "crypto/rand";var f=r.Read`, "s.inputs"},
		{"internal/catalog/fixture.go", `package catalog;import r "github.com/forgeplex/appkit/runtimeinput";var f=r.Fixture`, "s.inputs"},
		{"internal/catalog/tick.go", `package catalog;import j "github.com/forgeplex/appkit/job";var f=j.Every`, "禁止手写"},
		{"internal/postgres/tasks.go", `package postgres;import r "github.com/forgeplex/appkit/retention";var f=r.Register`, "禁止手写"},
		{"internal/catalog/l1.go", `package catalog; import c "github.com/forgeplex/appkit/cache";var f=c.New[string]`, "New"},
		{"internal/catalog/l2.go", `package catalog; import r "github.com/forgeplex/appkit/cache/redis";var f=r.New[string]`, "缓存装配"},
		{"internal/catalog/l2.go", `package catalog; import r "github.com/redis/go-redis/v9";var f=r.NewClient`, "缓存装配"},
		{"internal/catalog/side.go", `package catalog;import kit "github.com/forgeplex/appkit";var f=kit.Middleware`, "Middleware"},
		{"internal/catalog/call.go", `package catalog; import . "github.com/forgeplex/appkit";var f=Middleware`, "点导入"},
		{"internal/postgres/bad.go", `package postgres; import trx "github.com/forgeplex/appkit/pgtx";var f=trx.From`, "From"},
		{"internal/postgres/bad.go", `package postgres; import pg "github.com/jackc/pgx/v5/pgxpool";var f=pg.New`, "连接池"},
		{"gen/http/ops.gen.go", header + "package http", "内容不一致"},
		{"internal/module/module.go", "", "缺失"},
		{"internal/postgres/schematool/main.go", header + "package main", "已移除独立快照工具"},
		{"internal/catalog/op_obsolete.gen.go", header + "package catalog", "过期"},
		{"internal/postgres/old/go.mod", "module old", "根模块"},
	} {
		t.Run(tc.path+tc.why, func(t *testing.T) {
			d := t.TempDir()
			write(t, d, declaration, []byte(project))
			write(t, d, APIFile, []byte(ops+readOp))
			if err := Generate(t.Context(), d, false); err != nil {
				t.Fatal(err)
			}
			if tc.src == "" {
				if err := os.Remove(filepath.Join(d, tc.path)); err != nil {
					t.Fatal(err)
				}
			} else {
				write(t, d, tc.path, []byte(tc.src))
			}
			err := Generate(t.Context(), d, true)
			if err == nil || !strings.Contains(err.Error(), tc.path) || !strings.Contains(err.Error(), tc.why) {
				t.Fatalf("want %s, got %v", tc.why, err)
			}
		})
	}
	d := t.TempDir()
	write(t, d, declaration, []byte(project))
	write(t, d, APIFile, []byte(ops+readOp))
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	file := "gen/http/ops.gen.go"
	write(t, d, file, []byte(header+"package http"))
	write(t, d, APIFile, []byte(ops+writeOp))
	if err := Generate(t.Context(), d, false); err == nil || !strings.Contains(err.Error(), "拒绝覆盖") {
		t.Fatal("deleted unverified file", err)
	}
	if _, err := os.Stat(filepath.Join(d, "gen/inbox/ops.gen.go")); !os.IsNotExist(err) {
		t.Fatal("partial generation")
	}
	if b, err := os.ReadFile(filepath.Join(d, file)); err != nil || string(b) != header+"package http" {
		t.Error("lost manual edit")
	}
}

func TestSystemAndRemoteSelection(t *testing.T) {
	const system = "version: 2\nkind: system\nsystem: shop\nmodule: example.org/shop\nmodules:\n  - {path: example.org/catalog, postgres: true}\n"
	const pkg = "contracts: example.org/contracts\npackages:\n  - path: example.org/contracts/messages\n  - path: example.org/contracts/catalogv1\n"
	const remote = "    remotes: [{type: Service, name: blue, config: west}]\n"
	for _, data := range []string{system + pkg + remote, project + pkg + "    consumes: [{type: Service, field: Catalog, name: blue, optional: true}]\n" + remote} {
		p, err := manifest.ParseV2([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		out, err := Render(p, []byte(empty))
		if err != nil {
			t.Fatal(err)
		}
		main := string(out["cmd/"+p.Service()+"/main.go"])
		for _, part := range []string{`appkit.RemoteNamed[c1.Service]("blue"`, `remote.Lookup("west")`, "NewSecureClient(", "contract.SecureClientOptions", "Audience: audience", "Credentials: provider", "domain0.Module("} {
			if !strings.Contains(main, part) {
				t.Errorf("missing %s in %s", part, main)
			}
		}
		if strings.Contains(main, ".NewClient(") || strings.Contains(main, "/messages") {
			t.Fatal(main)
		}
		if p.Kind == "domain" {
			module := string(out["internal/module/module.go"])
			if !strings.Contains(module, "appkit.ResolveOptionalNamed[c1.Service]") || !strings.Contains(module, "appkit.DeclareDependency[c1.Service]") {
				t.Fatal(module)
			}
		}
	}
	d := t.TempDir()
	write(t, d, declaration, []byte(system))
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"queries.sql", "cmd/more/main.go", "internal/actions/job.go", "gen/http/handler.gen.go"} {
		write(t, d, f, []byte("package surprise"))
		if e := Generate(t.Context(), d, true); e == nil || !strings.Contains(e.Error(), f) {
			t.Fatalf("system allowed %s (%v)", f, e)
		}
		if e := os.Remove(filepath.Join(d, f)); e != nil {
			t.Fatal(e)
		}
	}
}

func TestRejectParallelOperationSource(t *testing.T) {
	d := t.TempDir()
	write(t, d, declaration, []byte(project))
	write(t, d, APIFile, []byte(empty))
	plan, err := Plan(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	write(t, d, retiredAPIFile, []byte(empty))
	if _, err := workspace.Apply(t.Context(), d, plan); err == nil {
		t.Fatal("applied after legacy source appeared")
	}
	if _, err := Plan(t.Context(), d); err == nil || !strings.Contains(err.Error(), retiredAPIFile) {
		t.Fatal(err)
	}
}

func TestManagedContractOutputs(t *testing.T) {
	d := t.TempDir()
	write(t, d, declaration, []byte(project))
	write(t, d, APIFile, []byte(ops+readOp))
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(d, APIFile)
	out := filepath.Join(d, "contract/api")
	if err := gen.CheckContract(input, out); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(out, "client.gen.go")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := []byte("// Code generated by appkit gen. DO NOT EDIT.\npackage api\n")
	if err := os.WriteFile(path, legacy, 0644); err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{true, false} {
		if err := Generate(t.Context(), d, check); err == nil || !strings.Contains(err.Error(), "备份并移出") {
			t.Fatalf("check=%v: %v", check, err)
		}
		if got, e := os.ReadFile(path); e != nil || !bytes.Equal(got, legacy) {
			t.Fatal("legacy file modified")
		}
	}
	edit := append(bytes.Clone(b), []byte("// edit\n")...)
	if err := os.WriteFile(path, edit, 0644); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{ops + readOp, empty} {
		write(t, d, APIFile, []byte(data))
		if err := Generate(t.Context(), d, false); err == nil {
			t.Fatal("edited SDK overwritten")
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(edit, after) {
			t.Fatal("lost edit")
		}
	}
	if err := os.WriteFile(path, b, 0644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	if err := gen.CheckContract(input, out); err != nil {
		t.Fatal(err)
	}
}
