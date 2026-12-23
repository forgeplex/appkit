package viz

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
targets:
  - {name: shop, mode: postgres}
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
