package assembly

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/contracttest"
)

func TestExportHTTPListener(t *testing.T) {
	dir := systemFixture(t)
	cfg := strings.NewReplacer("commandFlags: true", "commandFlags: true, requestGuard: true, http: {default: {services: [internal/web]}, tools: {services: [internal/tools]}}", "[internal/web]", "[internal/web, internal/tools]").Replace(fleet)
	write(t, dir, declaration, []byte(cfg))
	for _, name := range []string{"web", "tools"} {
		write(t, dir, "internal/"+name+"/handler.go", []byte("package "+name+`
import "net/http"
type Handler struct{}
func NewHandler()*Handler{return &Handler{}}
func (*Handler) Feed(http.ResponseWriter,*http.Request){}
`))
		write(t, dir, "http/"+name+".appkit", []byte(`syntax="v2"
@server(adapter:"internal/`+name+`")
service Streaming { @public @handler Feed get /`+name+` returns (sse) }`))
	}
	for _, surface := range []string{"", "tools"} {
		opt := ExportOptions{Target: "shop", Surface: surface, Kind: "openapi"}
		doc, err := ExportTarget(t.Context(), dir, opt)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(doc, []byte("x-appkit-request-guard: true")) != (surface == "") || bytes.Contains(doc, []byte("x-appkit-request-guard-if-surface-operations: true")) != (surface == "tools") {
			t.Fatal(string(doc))
		}
		if bytes.Contains(doc, []byte(`"/tools"`)) != (surface == "tools") || bytes.Contains(doc, []byte(`"/web"`)) != (surface == "") {
			t.Fatal(string(doc))
		}
		if _, err := os.Stat(filepath.Join(dir, "internal/web/appkit_http.gen.go")); !os.IsNotExist(err) {
			t.Fatal("export wrote a generated file", err)
		}
	}
	for _, o := range []ExportOptions{{Kind: "openapi", Target: "shop", Surface: "missing"}, {Kind: "go", Target: "shop"}, {Kind: "openapi", Target: "inventory-cli"}, {Kind: "openapi", Target: "editor"}} {
		if _, err := ExportTarget(t.Context(), dir, o); err == nil {
			t.Fatal("invalid", o)
		}
	}
}

func TestExportHTTPRoleAndPin(t *testing.T) {
	dir := systemFixture(t)
	const module = "example.org/domain-docs"
	const file = "internal/module/module.go"
	const cfg = `version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop:
    mode: postgres
    exposurePresets: {reader: books}
    exposure:
      docs.Lookup: {audience: user, provider: primary, policy: dashboard}
      docs.Create: {audience: user, provider: primary, policy: dashboard}
  books:
    mode: postgres
    exposure:
      docs.Lookup: {audience: user, provider: secondary, policy: dashboard}
modules:
- path: example.org/domain-docs
`
	write(t, dir, declaration, []byte(cfg))
	write(t, dir, "go.mod", []byte("module example.org/shop\n\ngo 1.27.4\nrequire "+module+" v0.1.0\n"))
	contracttest.Pin(t, dir, module, "v0.1.0", map[string]string{
		declaration: "version: 2\nkind: domain\ndomain: docs\nmodule: " + module + "\n",
		file: string(mark(file, []byte(`package module
func install(){
    reg.MountUserProtocol("Lookup","GET /files/{id}","docs:read",protocolHandler(&handlers.Lookup))
    reg.MountOperation("Create","POST /files","docs:write",h)
    reg.MountHandshake("Challenge","POST /docs/v1/starts/handshake","docs:manage",h)
    reg.MountHandshake("WrongMethod","GET /docs/v1/starts/handshake","docs:manage",h)
    reg.MountOperation("Hidden","GET /hidden","docs:read",h)
}`))),
	})
	for _, role := range []string{"", "all", "reader"} {
		out, err := ExportTarget(t.Context(), dir, ExportOptions{Target: "shop", Kind: "openapi", Role: role})
		if err != nil {
			t.Fatal(err)
		}
		spec := string(out)
		if !strings.Contains(spec, "x-appkit-operation-scope: target-wide") || !strings.Contains(spec, "x-appkit-operation-surface: runtime") || strings.Contains(spec, "secondary") != (role == "reader") || strings.Contains(spec, "docs:write") != (role != "reader") || strings.Contains(spec, "hidden") || !strings.Contains(spec, "docs:read") || !strings.Contains(spec, "registration-only") || !strings.Contains(spec, "v0.1.0") || !strings.Contains(spec, "/files/{id}") {
			t.Fatal(spec)
		}
	}
	if _, err := ExportTarget(t.Context(), dir, ExportOptions{Target: "shop", Kind: "openapi", Role: "unknown"}); err == nil {
		t.Fatal("unverified role")
	}
	for _, tc := range []struct {
		selection string
		valid     bool
	}{
		{"docs.Challenge: {audience: user}", false},
		{"docs.Challenge: {audience: user, provider: sessions, policy: owner}", true},
		{"docs.WrongMethod: {audience: user, provider: sessions, policy: owner}", false},
	} {
		write(t, dir, declaration, []byte(strings.Replace(cfg, "docs.Create: {audience: user, provider: primary, policy: dashboard}", tc.selection, 1)))
		if _, err := ExportTarget(t.Context(), dir, ExportOptions{Target: "shop", Kind: "openapi"}); (err == nil) != tc.valid || err != nil && !strings.Contains(err.Error(), "handshake") {
			t.Fatal(tc.selection, err)
		}
	}
	write(t, dir, declaration, []byte(strings.Replace(cfg, "docs.Create", "docs.Missing", 1)))
	if _, err := ExportTarget(t.Context(), dir, ExportOptions{Target: "shop", Kind: "openapi"}); err == nil || !strings.Contains(err.Error(), "docs.Missing") {
		t.Fatal("silently lost entry", err)
	}
}

func TestNoPartialSDKFromOtherListener(t *testing.T) {
	domain := t.TempDir()
	write(t, domain, declaration, []byte(project))
	write(t, domain, "contract/item.appkit", []byte(`syntax="v2"
domain catalog
permission read "Read"
type Key struct{ ID string }
type Item struct{ ID string Title string }
type Service interface { @permission(read) @query GetItem(Key) (Item,error) }
`))
	host := systemFixture(t)
	config := strings.Replace(fleet, "commandFlags: true", `commandFlags: true, http: {default: {contract: self}, tools: {services: [{service: internal/web, module: tools}]}}, session: {provider: sessions, policy: selfSession, permissions: ["catalog:read"]}`, 1) + "modules: [{path: example.org/catalog, postgres: true}]\n"
	write(t, host, declaration, []byte(config))
	write(t, host, "http/self.appkit", []byte(`syntax="v2"
@server(auth:selfSession) service user { @handler catalog.GetItem get /items/{id} }`))
	write(t, host, "http/web.appkit", []byte(`syntax="v2"
@server(adapter:"internal/web") service Web { @public @handler Events get /logs returns (sse) }`))
	write(t, host, "internal/web/routes.go", []byte(`package web
import "net/http"
type Handler struct{}
func NewHandler()*Handler{return &Handler{}}
func (*Handler) Events(http.ResponseWriter,*http.Request){}`))
	opt := ExportOptions{Domain: domain, Kind: "go", Target: "shop"}
	if _, err := ExportTarget(t.Context(), host, opt); err == nil || !strings.Contains(err.Error(), "domain operation bindings only") {
		t.Fatal("partial SDK", err)
	}
	opt.Kind = "openapi"
	data, err := ExportTarget(t.Context(), host, opt)
	if err != nil || !strings.Contains(string(data), "/items/{id}") || !strings.Contains(string(data), "no-store") || strings.Contains(string(data), "/logs") {
		t.Fatal("default listener", err)
	}
}
