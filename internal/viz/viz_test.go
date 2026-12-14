package viz

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRouteAnnotations(t *testing.T) {
	lines := []string{
		"// @route 创建可复用托管支付链接",
		"// @route desc: 以 request_no 为业务幂等键",
		"// @route tag: payment-links",
		"// @route req: CreatePaymentLinkRequest",
		"// @route res: 201 PaymentLinkResponse",
		"// @route query: status string optional [active|paused|archived] 状态筛选",
		"// @route enum: amount_mode [fixed|custom]",
		"// @route deprecated: use v2",
		"// @route bogus: invalid",
	}
	doc := parseRouteAnnotations(lines)
	if !doc.HasTag {
		t.Fatal("expected HasTag=true")
	}
	if doc.Summary != "创建可复用托管支付链接" {
		t.Errorf("summary=%q", doc.Summary)
	}
	if doc.Description != "以 request_no 为业务幂等键" {
		t.Errorf("desc=%q", doc.Description)
	}
	if doc.Tag != "payment-links" || doc.Deprecated != "use v2" {
		t.Errorf("tag=%q deprecated=%q", doc.Tag, doc.Deprecated)
	}
	if doc.ReqType != "CreatePaymentLinkRequest" || doc.ResStatus != 201 || doc.ResType != "PaymentLinkResponse" {
		t.Errorf("req=%q res=%d %q", doc.ReqType, doc.ResStatus, doc.ResType)
	}
	if len(doc.QueryOverrides) != 1 || doc.QueryOverrides[0].Name != "status" || len(doc.QueryOverrides[0].EnumValues) != 3 {
		t.Errorf("query overrides=%+v", doc.QueryOverrides)
	}
	if vals := doc.EnumOverrides["amount_mode"]; len(vals) != 2 || vals[0] != "fixed" || vals[1] != "custom" {
		t.Errorf("enum overrides=%+v", doc.EnumOverrides)
	}
	if len(doc.UnknownDirectives) != 1 || doc.UnknownDirectives[0] != "bogus" {
		t.Errorf("unknown directives=%+v", doc.UnknownDirectives)
	}
}

func TestUnifiedLintRulesAndSeverity(t *testing.T) {
	snap := &WorkspaceSnapshot{
		RootPath: "/tmp/ws",
		Repos: []RepoInfo{
			{
				Name:   "demo-svc",
				Domain: "demo",
				Permissions: []PermissionInfo{
					{Repo: "demo-svc", Domain: "demo", Code: "demo:read", BoundRoutes: 1},
					{Repo: "demo-svc", Domain: "demo", Code: "demo:unused", BoundRoutes: 0},
				},
				Routes: []RouteInfo{
					{
						Repo: "demo-svc", Domain: "demo", Method: "POST", Pattern: "/demo/v1/items",
						Permission: "demo:undeclared", File: "internal/module/module.go", Line: 42,
						DocStub: "// @route Create item",
						DocIssues: []RouteDocIssue{
							{Severity: "error", Rule: "route-doc-missing", File: "internal/module/module.go", Line: 42, Route: "POST /demo/v1/items", Repo: "demo-svc", Message: "missing @route"},
						},
					},
				},
			},
		},
		RLSAudit: []RLSAuditIssue{
			{Repo: "demo-svc", Domain: "demo", Table: "orders", File: "db/migrations/0002_orders.sql", EnableRLS: false, ForceRLS: false, Severity: "error"},
			{Repo: "demo-svc", Domain: "demo", Table: "items", File: "db/migrations/0003_items.sql", EnableRLS: true, ForceRLS: false, Severity: "warn"},
			{Repo: "ext:email", Domain: "email", Table: "messages", File: "migrations", EnableRLS: false, ForceRLS: false, Severity: "error"},
		},
	}

	rep := BuildUnifiedLintReport(snap, LintOptions{IncludeInfo: true, IncludeExternal: true})
	if rep.Summary.Errors != 2 {
		t.Errorf("expected 2 errors (perm-undeclared-bound + rls-missing-enable), got %d (%+v)", rep.Summary.Errors, rep.Summary.ByRule)
	}
	if rep.Summary.Warnings != 2 {
		t.Errorf("expected 2 warnings (rls-missing-force + route-doc-missing), got %d (%+v)", rep.Summary.Warnings, rep.Summary.ByRule)
	}
	if rep.Summary.Advisories != 1 {
		t.Errorf("expected 1 advisory (rls-upstream-missing-enable), got %d", rep.Summary.Advisories)
	}
	if rep.Summary.Infos != 1 {
		t.Errorf("expected 1 info (perm-unused-declared), got %d", rep.Summary.Infos)
	}
	if !ShouldFailLint(rep, "error") || !ShouldFailLint(rep, "warning") || ShouldFailLint(rep, "none") {
		t.Errorf("unexpected ShouldFailLint behavior")
	}

	repLocal := BuildUnifiedLintReport(snap, LintOptions{IncludeInfo: false, IncludeExternal: false})
	if repLocal.Summary.Advisories != 0 {
		t.Errorf("expected 0 advisories when IncludeExternal=false, got %d", repLocal.Summary.Advisories)
	}
}

func TestParseGitDiffHunks(t *testing.T) {
	diff := `diff --git a/internal/bff/admin/admin.go b/internal/bff/admin/admin.go
index 111..222 100644
--- a/internal/bff/admin/admin.go
+++ b/internal/bff/admin/admin.go
@@ -10 +12 @@ func register() {
-	oldLine()
+	mountAdmin("GET /bff/admin/v1/new", PermRead, h.handleNew)
@@ -20,0 +25,3 @@ func register() {
+	line25()
+	line26()
+	line27()
@@ -40,2 +44,0 @@ func register() {
-	deletedA()
-	deletedB()
`
	ch := &gitChangedRepo{
		files:     map[string]bool{},
		untracked: map[string]bool{"internal/bff/admin/brand_new.go": true},
		hunks:     map[string][]lineRange{},
	}
	parseGitDiffHunks(diff, ch)

	f := "internal/bff/admin/admin.go"
	if !ch.files[f] {
		t.Fatalf("expected file %s in changed set", f)
	}
	if ch.hasLine(f, 11) || !ch.hasLine(f, 12) || ch.hasLine(f, 13) {
		t.Errorf("single-line hunk mismatch: 11=%v 12=%v 13=%v", ch.hasLine(f, 11), ch.hasLine(f, 12), ch.hasLine(f, 13))
	}
	if ch.hasLine(f, 24) || !ch.hasLine(f, 25) || !ch.hasLine(f, 27) || ch.hasLine(f, 28) {
		t.Errorf("multi-line hunk mismatch: 24=%v 25=%v 27=%v 28=%v", ch.hasLine(f, 24), ch.hasLine(f, 25), ch.hasLine(f, 27), ch.hasLine(f, 28))
	}
	if ch.hasLine(f, 44) {
		t.Errorf("pure deletion hunk should not match line 44")
	}
	if !ch.hasLine("internal/bff/admin/brand_new.go", 99) {
		t.Errorf("untracked new file should match any line")
	}
}

func TestScanWorkspaceFixture(t *testing.T) {
	ws := t.TempDir()
	domDir := filepath.Join(ws, "demo")
	for _, sub := range []string{"contract", "internal/demo", "internal/http", "internal/module", "db/migrations"} {
		if err := os.MkdirAll(filepath.Join(domDir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(domDir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(".appkit.yml", "version: 2\nkind: domain\ndomain: demo\nmodule: github.com/forgeplex/demo\npostgres: true\n")
	mustWrite("contract/contract.yaml", "version: 1\noperations: []\n")
	mustWrite("go.mod", "module github.com/forgeplex/demo\n\ngo 1.24\n")
	mustWrite("internal/demo/permission.go", `package demo
import "github.com/forgeplex/appkit"
const PermWrite = "demo:write"
func PermissionCatalog() []appkit.PermissionDecl {
	return []appkit.PermissionDecl{{Code: PermWrite, Name: "Write", Category: "demo"}}
}
`)
	mustWrite("internal/http/handler.go", `package http
import "net/http"
type CreateReq struct {
	Mode string `+"`json:\"mode\" validate:\"required,oneof=fast slow\"`"+`
}
type CreateRes struct {
	ID string `+"`json:\"id\"`"+`
}
func CreateItem() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CreateReq
		_ = decodeJSON(r, &req)
		writeJSON(w, http.StatusCreated, CreateRes{ID: "1"})
	})
}
`)
	mustWrite("internal/module/module.go", `package module
import (
	"github.com/forgeplex/appkit"
	"github.com/forgeplex/demo/internal/demo"
	demohttp "github.com/forgeplex/demo/internal/http"
)
func register(reg *appkit.Registry) {
	// @route Create a demo item
	reg.MountPermission("POST /demo/v1/items", demo.PermWrite, demohttp.CreateItem())
}
`)
	mustWrite("db/migrations/0002_items.sql", `CREATE TABLE "demo"."items" (
	id uuid PRIMARY KEY,
	tenant_id text NOT NULL
);
ALTER TABLE "demo"."items" ENABLE ROW LEVEL SECURITY;
ALTER TABLE "demo"."items" FORCE ROW LEVEL SECURITY;
`)

	snap, err := ScanWorkspace(ws)
	if err != nil {
		t.Fatalf("ScanWorkspace: %v", err)
	}
	if len(snap.Repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(snap.Repos))
	}
	r := snap.Repos[0]
	if len(r.Routes) != 1 {
		t.Fatalf("expected 1 route, got %d", len(r.Routes))
	}
	rt := r.Routes[0]
	if rt.Summary != "Create a demo item" || rt.DocStatus != "ok" {
		t.Errorf("unexpected route doc: summary=%q status=%q", rt.Summary, rt.DocStatus)
	}
	if rt.Spec == nil || rt.Spec.RequestType != "CreateReq" || rt.Spec.ResponseType != "CreateRes" || rt.Spec.ResponseStatus != 201 {
		t.Errorf("unexpected route spec: %+v", rt.Spec)
	}
	if snap.UnifiedLint.Summary.Errors != 0 || snap.UnifiedLint.Summary.Warnings != 0 {
		t.Errorf("expected 0 errors & 0 warnings, got %+v", snap.UnifiedLint.Summary)
	}
}

func TestRequireSameOriginPOST(t *testing.T) {
	srv := &appServer{
		root: t.TempDir(),
		snap: &WorkspaceSnapshot{},
	}
	h, err := newMux(srv)
	if err != nil {
		t.Fatalf("newMux: %v", err)
	}

	cases := []struct {
		name       string
		headers    map[string]string
		wantStatus int
	}{
		{
			name:       "missing studio header",
			headers:    map[string]string{"Content-Type": "application/json"},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "cross-site fetch metadata rejected",
			headers: map[string]string{
				"X-AppKit-Studio": "1",
				"Sec-Fetch-Site":  "cross-site",
				"Content-Type":    "application/json",
			},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "cross-origin header rejected",
			headers: map[string]string{
				"X-AppKit-Studio": "1",
				"Origin":          "https://evil.example",
				"Content-Type":    "application/json",
			},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "non-json content-type rejected",
			headers: map[string]string{
				"X-AppKit-Studio": "1",
				"Origin":          "http://127.0.0.1:4317",
				"Sec-Fetch-Site":  "same-origin",
				"Content-Type":    "text/plain",
			},
			wantStatus: http.StatusUnsupportedMediaType,
		},
		{
			name: "legitimate same-origin workbench request allowed",
			headers: map[string]string{
				"X-AppKit-Studio": "1",
				"Origin":          "http://127.0.0.1:4317",
				"Sec-Fetch-Site":  "same-origin",
				"Content-Type":    "application/json",
			},
			wantStatus: http.StatusNotFound, // reaches handler -> repo not found
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4317/api/plan/apply", strings.NewReader(`{"repo":"missing"}`))
			req.Host = "127.0.0.1:4317"
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Errorf("got status %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}

	t.Run("dns rebinding non-loopback host rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "http://evil.example:4317/api/plan/apply", strings.NewReader(`{"repo":"missing"}`))
		req.Host = "evil.example:4317"
		req.Header.Set("X-AppKit-Studio", "1")
		req.Header.Set("Origin", "http://evil.example:4317")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("got status %d, want %d (body=%s)", rec.Code, http.StatusForbidden, rec.Body.String())
		}
	})
}

func TestChangedModeDetectsScannedRLSGap(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	ws := t.TempDir()
	domDir := filepath.Join(ws, "demo")
	if err := os.MkdirAll(filepath.Join(domDir, "db", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(domDir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(".appkit.yml", "version: 2\nkind: domain\ndomain: demo\nmodule: github.com/forgeplex/demo\npostgres: true\n")
	mustWrite("go.mod", "module github.com/forgeplex/demo\n\ngo 1.24\n")
	mustWrite("db/migrations/0001_init.sql", "CREATE SCHEMA IF NOT EXISTS demo;\n")

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", domDir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("add", ".")
	runGit("commit", "-m", "init")

	// Add a new migration with tenant_id but missing ENABLE RLS
	mustWrite("db/migrations/0002_orders.sql", `CREATE TABLE "demo"."orders" (
	id uuid PRIMARY KEY,
	tenant_id text NOT NULL
);
`)

	snap, err := ScanWorkspace(ws)
	if err != nil {
		t.Fatalf("ScanWorkspace: %v", err)
	}
	rep := BuildUnifiedLintReport(snap, LintOptions{ChangedOnly: true})
	if rep.Summary.Errors != 1 || rep.Summary.ByRule["rls-missing-enable"] != 1 {
		t.Fatalf("expected 1 rls-missing-enable error in -changed mode, got summary=%+v issues=%+v", rep.Summary, rep.Issues)
	}
}

func TestParseOutboxListOutput(t *testing.T) {
	raw := `EVENT_ID                               TOPIC                ATTEMPTS  FAILED_AT           LAST_ERROR
11111111-2222-3333-4444-555555555555   invoice.paid                5  2026-12-09 14:30:00 downstream timeout
aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee   checkout.expired            3  2026-12-09 15:00:05 503 unavailable

共 2 条。修复消费方后放回：appkit outbox -schema invoice -dsn ... <EVENT_ID>…`

	items := parseOutboxListOutput(raw)
	if len(items) != 2 {
		t.Fatalf("expected 2 dead letters (header & footer excluded), got %d: %+v", len(items), items)
	}
	if items[0].ID != "11111111-2222-3333-4444-555555555555" || items[0].Topic != "invoice.paid" || items[0].Attempts != "5" || items[0].CreatedAt != "2026-12-09 14:30:00" || items[0].LastError != "downstream timeout" {
		t.Errorf("unexpected item[0]: %+v", items[0])
	}
	if items[1].ID != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || items[1].Topic != "checkout.expired" || items[1].Attempts != "3" || items[1].CreatedAt != "2026-12-09 15:00:05" || items[1].LastError != "503 unavailable" {
		t.Errorf("unexpected item[1]: %+v", items[1])
	}
}
