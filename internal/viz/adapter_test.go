package viz

import (
	"crypto/sha256"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/internal/manifest"
)

func TestAdapterDocSources(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "apps", "host", "server")
	put := func(path, src string) {
		t.Helper()
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put(".appkit.yml", `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop: {}
adapters:
  transport: [web]
`)
	scan := func() *WorkspaceSnapshot {
		t.Helper()
		s, err := ScanWorkspace(dir)
		if err != nil || len(s.Repos) != 1 {
			t.Fatal(err)
		}
		if d := s.Repos[0].Declarations; d == nil || d.Error != "" {
			t.Fatal(d)
		}
		return s
	}
	if r := scan().RouteDocLint; r.Status != "not_applicable" || r.CoveragePct != 0 {
		t.Fatal(r)
	}
	put("web/handler.go", `//go:build special

package web
func register(){ registry.MountPublic(dynamic,h) }
`)
	if r := scan().RouteDocLint; r.Status != "unresolved" || r.UnresolvedSites != 1 || r.CoveragePct != 0 {
		t.Fatal(r)
	}
	put("web/handler.go", `package web
func register(){
// @route Home
registry.MountPublic("GET /home",h)
registry.MountPublic(dynamic,h)
}
`)
	put("http/api.appkit", `syntax = "v2"
@server(adapter:"web")
service Books {
 @doc "Publish\nres: 204"
 @permission("books:write") @handler submit post /books
}
`)
	s := scan()
	r := s.RouteDocLint
	if r.Status != "partial" || r.TotalRoutes != 2 || r.DocumentedRoutes != 2 || r.UnresolvedSites != 1 {
		t.Fatal(r)
	}
	for _, route := range s.Repos[0].Routes {
		switch route.Pattern {
		case "/home":
			if route.File != "web/handler.go" || route.Line != 4 || route.Security != "public" {
				t.Fatal(route)
			}
		case "/books":
			if route.File != "http/api.appkit" || route.Line != 4 || route.Adapter != "web" || route.Service != "Books" || route.Permission != "books:write" || route.Security != "permission" || route.Summary != "Publish" || route.Spec.ResponseStatus != 204 || !strings.HasPrefix(route.DocStub, "@doc") {
				t.Fatal(route)
			}
		default:
			t.Fatal(route)
		}
	}
}

func TestSystemInspectsPinnedPermissionsOnlyForItsOwnModules(t *testing.T) {
	dir := t.TempDir()
	const module = "example.org/store-books"
	config := manifest.Project{Kind: "system", Modules: []manifest.Module{{Path: module}}}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/shop\ngo 1.27.4\nrequire "+module+" v0.1.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	contracttest.Pin(t, dir, module, "v0.1.0", map[string]string{
		".appkit.yml": "version: 2\nkind: domain\ndomain: books\nmodule: " + module + "\n",
		"internal/books/policies.go": `package books
import "github.com/forgeplex/appkit"
const Read="books:read"
func protocolPermissions() []appkit.PermissionDecl{
	return []appkit.PermissionDecl{{Code:Read}}
}`,
		"internal/tools/code.go": `package tools
import "github.com/forgeplex/appkit"
var example=appkit.PermissionDecl{ Code:"books:edit" }`,
		"internal/books/fake_test.go": `package books
import "github.com/forgeplex/appkit"
var example=appkit.PermissionDecl{ Code:"books:delete" }`,
	})
	data := pinnedPermissions(dir, &config)
	if len(data) != 1 || data[0].Code != "books:read" {
		t.Fatal(data)
	}
	routes := []RouteInfo{{Permission: "books:read"}, {Permission: "books:edit"}}
	w := WorkspaceSnapshot{Repos: []RepoInfo{{Name: "shop", ModulePermissions: data, Routes: routes}, {Name: "other", Routes: routes}}}
	rep := BuildUnifiedLintReport(&w, LintOptions{Categories: []string{"permission"}})
	missing := map[string]int{}
	for _, i := range rep.Issues {
		if i.Rule == "perm-undeclared-bound" {
			missing[i.Repo]++
		}
	}
	if missing["shop"] != 1 || missing["other"] != 2 {
		t.Fatal(rep.Issues)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.sum"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if len(pinnedPermissions(dir, &config)) != 0 {
		t.Fatal("accepted missing pin")
	}
}

func TestSchemeUsesFunctionLocalConstant(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "service.go", `package web
import "github.com/forgeplex/appkit"
const key="other"
func register() {
	const key="web"
	r.AuthScheme(appkit.AuthSchemeDecl{Name:key},wrap)
	r.AuthPolicies(appkit.AuthPolicyDecl{Scheme:key,Code:"write"})
}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	var r RepoInfo
	extractAuthSchemesAndPolicies(&parsedGoFile{pkg: "web", file: f}, &r, map[string]string{"web.key": "other"}, map[string]bool{}, map[string]bool{})
	if len(r.AuthSchemes) != 1 || r.AuthSchemes[0].Name != "web" || len(r.AuthPolicies) != 1 || r.AuthPolicies[0].Scheme != "web" {
		t.Fatal(r.AuthSchemes, r.AuthPolicies)
	}
}

func TestAdapterSchemaAndInheritedProtocol(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "apps", "host", "server")
	put := func(file, src string) {
		t.Helper()
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	const module = "example.org/domain-catalog"
	const config = `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop: {}
adapters:
  transport: [internal/web]
modules:
  - path: example.org/domain-catalog
`
	put(".appkit.yml", config)
	put("go.mod", "module example.org/shop\ngo 1.27.4\nrequire "+module+" v0.1.0\n")
	const file = "internal/module/module.go"
	const body = `package module
func install(){reg.MountPublic("POST /hook",protocolHandler(&handlers.Notify))}
`
	contracttest.Pin(t, dir, module, "v0.1.0", map[string]string{
		".appkit.yml": "version: 2\nkind: domain\ndomain: catalog\nmodule: " + module + "\n",
		file:          fmt.Sprintf("// Code generated by appkit gen app. DO NOT EDIT.\n// sha256: %x\n%s", sha256.Sum256([]byte(file+"\x00"+body)), body),
	})
	put("http/web.appkit", `syntax="v2"
import catalog "example.org/domain-catalog"
type Input struct { Item string Locale *string Text string }
type View struct { Title string Info struct { Label string } }
@server(adapter:"internal/web") service Hooks { @expose catalog.Notify }
@server(adapter:"internal/web") service Storefront {
 @doc "Update item"
 @authenticated @handler Change post /items/{item} (Input) returns (View) {Item=path.item Locale=query.lang Text=body.title}
}
`)
	s, err := ScanWorkspace(dir)
	if err != nil || len(s.Repos) != 1 {
		t.Fatal(err)
	}
	if r := s.RouteDocLint; r.TotalRoutes != 2 || r.ExemptRoutes != 1 || r.DocumentedRoutes != 1 || r.MissingRoutes != 0 || r.CoveragePct != 100 {
		t.Fatal(r, s.Repos[0].Declarations)
	}
	for _, r := range s.Repos[0].Routes {
		if len(r.DocIssues) > 0 {
			t.Fatal(r.DocIssues)
		}
		if r.Expose != "" {
			if r.DocStatus != "exempt" || r.DocStub != "" {
				t.Fatal(r)
			}
			continue
		}
		if r.DocStub != `@doc "Update item"` {
			t.Fatalf("duplicated declaration in hint %q", r.DocStub)
		}
		b := r.Spec
		if b == nil || b.ResponseType != "View" || len(b.ResponseBody) != 2 || len(b.ResponseBody[0].Children) != 1 || b.ResponseBody[0].Children[0].Name != "label" || len(b.RequestBody) != 1 || b.RequestBody[0].Name != "title" || len(b.QueryParams) != 1 || b.QueryParams[0].Name != "lang" || !b.QueryParams[0].Optional || len(b.PathParams) != 1 || b.PathParams[0].Name != "item" {
			t.Fatal(b)
		}
	}

	// A second executable on the same listener does not create another
	// declaration or duplicate routes. A distinct listener does.
	put(".appkit.yml", strings.Replace(config, "  shop: {}", `  backup:
    http: {portal: {services: [internal/web]}}
  shop:
    http:
      portal: {services: [internal/web]}
      default: {services: [internal/web]}`, 1))
	put("internal/web/web.go", "package web\ntype Handler struct{}\nfunc NewHandler()*Handler{return &Handler{}}\n")
	selected, err := ScanWorkspace(dir)
	if err != nil || len(selected.Repos) != 1 {
		t.Fatal(err)
	}
	repo := selected.Repos[0]
	if len(repo.Routes) != 4 || len(repo.Surfaces) != 1 || repo.Surfaces[0].Name != "portal" || repo.Surfaces[0].RouteCount != 2 ||
		repo.Declarations == nil || len(repo.Declarations.Adapters) != 2 {
		t.Fatal(repo.Routes, repo.Surfaces, repo.Declarations)
	}
	seen := map[string]bool{}
	for _, r := range repo.Routes {
		want := []string{"shop"}
		if r.Surface == "portal" {
			want = append(want, "backup")
		} else if r.Surface != "" || !slices.ContainsFunc(s.Repos[0].Routes, func(v RouteInfo) bool { return v.ID == r.ID }) {
			t.Fatalf("default route identity changed: %+v", r)
		}
		if r.ID == "" || seen[r.ID] || !slices.Equal(r.Applications, want) || r.DocStatus == "missing" ||
			r.Expose == "" && (r.Spec == nil || r.Spec.ResponseType != "View") {
			t.Fatalf("listener projection: %+v", r)
		}
		seen[r.ID] = true
	}
}

func TestPresetApplicationsShareTheSelectedListener(t *testing.T) {
	const config = `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop:
    exposure: {catalog.Read: {audience: public}}
    exposurePresets: {read: alpha}
  alpha:
    exposure: {catalog.Read: {audience: public}}
    http: {portal: {services: [internal/web]}}
adapters: {transport: [internal/web]}
`
	p, err := manifest.ParseV2([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	got := adapterApplications(p)["internal/web"]
	if len(got) != 1 || !slices.Equal(got["portal"], []string{"shop", "alpha"}) {
		t.Fatal(got)
	}
}

func TestAdapterResponseCardinality(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "http"), 0755); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		".appkit.yml": `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop: {}
adapters:
  transport: [internal/web]
`,
		"http/api.appkit": `syntax = "v2"
type Item struct { ID string }
@server (adapter: "internal/web")
service Shop {
    @doc "List items"
    @public @handler List get /items returns (native []Item)
    @doc "Read item"
    @public @handler Read get /item returns { 200 (native Item) 202 (native []Item, ...) }
    @doc "Download"
    @public @handler Download get /download
}
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := ScanWorkspace(dir)
	if err != nil || len(s.Repos) != 1 || len(s.Repos[0].Routes) != 3 {
		t.Fatal(err, s)
	}
	for _, r := range s.Repos[0].Routes {
		switch r.Pattern {
		case "/items":
			if r.Spec == nil || r.Spec.ResponseType != "[]Item" || len(r.Spec.Responses) != 1 || !r.Spec.Responses[0].Array {
				t.Fatal(r.Spec)
			}
		case "/item":
			if r.Spec == nil || len(r.Spec.Responses) != 2 || r.Spec.Responses[0].Array || !r.Spec.Responses[1].Array || !r.Spec.Responses[1].Open {
				t.Fatal(r.Spec)
			}
		}
	}
	lint := BuildUnifiedLintReport(s, LintOptions{Categories: []string{"route-doc"}})
	if len(lint.Issues) != 1 || !strings.Contains(lint.Issues[0].Fix, "returns") {
		t.Fatal(lint.Issues)
	}
}

func TestDomainProtocolResponseInventory(t *testing.T) {
	dir := t.TempDir()
	const config = `version: 2
kind: domain
domain: jobs
module: example.org/jobs
postgres: true
exposure:
  jobs.Receipt: {audience: user}
`
	const src = `syntax = "v2"
domain jobs
type View struct { ID string }
service jobs {
    @protocol Receipt {
        @permission("jobs:read") get "/jobs/receipt/{id}" returns (native View, ...) headers ("Cache-Control": "no-store")
    }
    @protocol Callback {
        @scheme("gateway", "write") post "/jobs/notify" returns (native)
    }
    @protocol Ready {
        @public get "/jobs/tracker" returns { 200 (native View) 202 (native) }
        @public get "/jobs/list" returns { 200 (native []View) 202 (native) }
        @public get "/jobs/runs/{id}/ping" returns (native View)
        @public get "/jobs/archive"
    }
    @protocol Events {
        @internal post "/jobs/events/{id}" returns (sse)
    }
}
`
	put := func(file, text string) {
		t.Helper()
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	const dsl = "contract/jobs.appkit"
	const module = "internal/module/module.go"
	const checker = "internal/http/handler.go"
	put(".appkit.yml", config)
	put(dsl, src)
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	scan := func(want ...string) map[string]RouteInfo {
		t.Helper()
		s, err := ScanWorkspace(dir)
		if err != nil || len(s.Repos) != 1 {
			t.Fatal(err)
		}
		if d := s.Repos[0].Declarations; d == nil || d.Error != "" {
			t.Fatal(d)
		}
		routes := map[string]RouteInfo{}
		for _, r := range s.Repos[0].Routes {
			routes[r.Pattern] = r
		}
		var warnings []string
		for _, issue := range s.RouteDocLint.Issues {
			if issue.Rule == "route-doc-untyped-response" {
				warnings = append(warnings, issue.Route)
			}
		}
		slices.Sort(warnings)
		if !slices.Equal(warnings, want) {
			t.Fatal(warnings)
		}
		return routes
	}
	routes := scan("GET /jobs/archive")
	snap, err := ScanWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	lint := BuildUnifiedLintReport(snap, LintOptions{Categories: []string{"route-doc"}})
	if len(lint.Issues) != 1 || !strings.Contains(lint.Issues[0].Fix, "returns in @protocol Ready") {
		t.Fatalf("generated source advice: %+v", lint.Issues)
	}
	if len(routes) != 7 {
		t.Fatal(len(routes))
	}
	for _, route := range routes {
		if route.DocStub != "" {
			t.Fatal("generated file has a comment suggestion", route.DocStub)
		}
	}
	archive := routes["/jobs/archive"]
	if len(archive.DocIssues) != 1 || !strings.Contains(archive.DocIssues[0].Message, "returns in @protocol Ready") {
		t.Fatal(archive.DocIssues)
	}
	user := routes["/jobs/receipt/{id}"]
	if user.Security != "permission" || user.Permission != "jobs:read" || user.File != module || user.Summary != "Receipt" || user.Spec == nil || len(user.Spec.PathParams) != 1 || len(user.Spec.Responses) != 1 {
		t.Fatalf("%+v", user)
	}
	res := user.Spec.Responses[0]
	if res.Status != 200 || !res.Open || res.Headers["Cache-Control"] != "no-store" || res.Type != "View" || len(res.Fields) != 1 || res.Fields[0].Name != "id" {
		t.Fatal(res)
	}
	signed := routes["/jobs/notify"]
	if signed.Security != "api-auth" || signed.AuthScheme != "gateway" || signed.AuthPolicy != "write" || signed.Spec == nil || signed.Spec.ResponseStatus != 204 {
		t.Fatal(signed)
	}
	if s := routes["/jobs/tracker"].Spec; s == nil || len(s.Responses) != 2 || s.ResponseStatus != 0 || s.Responses[1].Status != 202 {
		t.Fatal(s)
	}
	list := routes["/jobs/list"].Spec
	if list == nil || len(list.Responses) != 2 || !list.Responses[0].Array || list.Responses[0].Type != "View" || list.Responses[1].Array || routes["/jobs/tracker"].Spec.Responses[0].Array {
		t.Fatalf("lost response cardinality: %+v", list)
	}
	if r := routes["/jobs/events/{id}"]; r.Security != "internal-service" || r.Spec == nil || len(r.Spec.Responses) != 1 || r.Spec.Responses[0].Kind != "sse" {
		t.Fatal(r)
	}
	ping := routes["/jobs/runs/{id}/ping"]
	if ping.DocStatus != "ok" || ping.Spec == nil || len(ping.Spec.PathParams) != 1 || ping.Spec.ResponseType != "View" || len(ping.Spec.Notes) != 0 {
		t.Fatalf("business route mistaken for a probe: %+v", ping)
	}
	internal := routes["/jobs/events/{id}"]
	contracts := map[string]*ContractSpec{"first": {System: "jobs"}, "second": {System: "jobs"}}
	spec := buildRouteSpec(&internal, nil, nil, contracts)
	if len(spec.PathParams) != 1 || spec.ContractPkg != "" || len(spec.Notes) != 0 {
		t.Fatalf("protocol associated with unrelated RPC: %+v", spec)
	}
	// A coincident path, permission or auth label cannot establish ownership.
	index := func(bindings ...assembly.AdapterBinding) protocolResponses {
		return indexProtocolResponses(&RepoInfo{Kind: "domain", Declarations: &DeclarationReport{Adapters: bindings}})
	}
	b := *user.declaredBinding
	if index(b, b, b).match(&user) != nil {
		t.Fatal("ambiguous protocol")
	}
	for _, security := range []string{"auth", "authenticated", "mount", "", "unknown", "public", "api-auth", "internal-service"} {
		route := user
		route.Security = security
		if index(b).match(&route) != nil {
			t.Fatalf("unexpected match for %q", security)
		}
	}
	for _, change := range []func(*assembly.AdapterBinding){
		func(x *assembly.AdapterBinding) { x.Authenticated = true },
		func(x *assembly.AdapterBinding) { x.Permission = "jobs:write" },
		func(x *assembly.AdapterBinding) { x.Public = true },
		func(x *assembly.AdapterBinding) { x.VerifiedModule = "other.go" },
	} {
		altered := b
		change(&altered)
		if index(altered).match(&user) != nil {
			t.Fatalf("unexpected match for %+v", altered)
		}
	}
	badPolicy := *signed.declaredBinding
	badPolicy.Policy = "read"
	if index(badPolicy).match(&signed) != nil {
		t.Fatal("auth policy mismatch")
	}
	for _, file := range []string{"internal/module/a.go", "internal/module/z.go"} {
		put(file, `package module
import ("net/http"; "github.com/forgeplex/appkit")
func Extra(reg *appkit.Registry) {
 // @route Separate registration
 reg.MountPublic("GET /jobs/tracker", http.NotFoundHandler())
}
`)
		dup, err := ScanWorkspace(dir)
		if err != nil {
			t.Fatal(err)
		}
		if dup.RouteDocLint.TotalRoutes != 8 {
			t.Fatalf("lost registration in %s: %+v", file, dup.RouteDocLint)
		}
		missing := false
		for _, issue := range dup.RouteDocLint.Issues {
			if issue.File == file && issue.Route == "GET /jobs/tracker" && issue.Rule == "route-doc-untyped-response" {
				missing = true
			}
		}
		if !missing {
			t.Fatalf("missing diagnostic for %s: %+v", file, dup.RouteDocLint)
		}
		if err := os.Remove(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
	stale := []string{"GET /jobs/archive", "GET /jobs/list", "GET /jobs/receipt/{id}", "GET /jobs/tracker", "POST /jobs/notify"}
	for _, file := range []string{module, checker, dsl} {
		body, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		switch file {
		case dsl:
			put(dsl, strings.Replace(src, "no-store", "private", 1))
		case module:
			// Preserve path and permission but change the user protocol identity.
			put(module, strings.Replace(string(body), `MountUserProtocol("Receipt"`, `MountUserProtocol("Other"`, 1))
		default:
			put(file, string(body)+"\n// drift\n")
		}
		if err := assembly.Generate(t.Context(), dir, true); err == nil {
			t.Fatalf("%s drift not detected", file)
		}
		scan(stale...)
		put(file, string(body))
	}
	if err := os.Remove(filepath.Join(dir, checker)); err != nil {
		t.Fatal(err)
	}
	scan(stale...)
}

func TestExplicitBoundariesSuppressUntypedAdvisory(t *testing.T) {
	dir := t.TempDir()
	put := func(file, text string) {
		t.Helper()
		p := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", "module example.org/boundary\n\ngo 1.27.4\n")
	put(".appkit.yml", `version: 2
kind: system
system: shop
module: example.org/boundary
applications:
  shop:
    mode: embedded
    http:
      default:
        services: [internal/web]
adapters:
  transport: [internal/web]
`)
	put("internal/web/handler.go", `package web
import "net/http"
type Handler struct{}
func NewHandler() *Handler { return &Handler{} }
func (*Handler) Download(http.ResponseWriter, *http.Request) {}
func (*Handler) Callback(http.ResponseWriter, *http.Request) {}
func (*Handler) Webhook(http.ResponseWriter, *http.Request) {}
`)
	put("http/web.appkit", `syntax = "v2"
@server (adapter: "internal/web")
service Web {
    @doc "导出 CSV 文件"
    @public
    @handler Download
    get /export returns (binary "text/csv")

    @doc "登录回调跳转"
    @public
    @handler Callback
    get /auth/callback returns {
        303 (redirect)
    }

    @doc "合作伙伴回调透传"
    @public
    @handler Webhook
    post /partner/webhook returns (passthrough)
}
`)
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	snap, err := ScanWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, iss := range snap.RouteDocLint.Issues {
		if iss.Rule == "route-doc-untyped-response" {
			t.Fatalf("explicit native boundary emitted untyped-response advisory: %+v", iss)
		}
	}
	if len(snap.Repos) != 1 || len(snap.Repos[0].Routes) != 3 {
		t.Fatalf("unexpected routes: %+v", snap.Repos)
	}
	kinds := map[string]string{}
	for _, r := range snap.Repos[0].Routes {
		if r.Spec == nil || len(r.Spec.Responses) != 1 {
			t.Fatalf("missing response spec on %s: %+v", r.Pattern, r.Spec)
		}
		kinds[r.Pattern] = r.Spec.Responses[0].Kind
	}
	if kinds["/export"] != "binary" || kinds["/auth/callback"] != "redirect" || kinds["/partner/webhook"] != "passthrough" {
		t.Fatalf("unexpected boundary kinds: %+v", kinds)
	}
}
