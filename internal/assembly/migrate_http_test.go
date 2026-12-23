package assembly

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/tools/go/packages"
)

func webFixture(t *testing.T) string {
	t.Helper()
	dir := systemFixture(t)
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo)))
	return dir
}

func TestMigrateHTTP(t *testing.T) {
	dir := webFixture(t)
	const file = "internal/web/routes.go"
	const code = `package web
import (
	"github.com/forgeplex/appkit"
	nethttp "net/http"
)
const prefix="/a"
type endpoint struct{}
func (*endpoint) one(nethttp.ResponseWriter,*nethttp.Request){}
func (*endpoint) two(nethttp.ResponseWriter,*nethttp.Request){}
func install(listener *appkit.Registry,e *endpoint,enabled bool,dynamic string) {
	if enabled {
		// @route first
		// @route res: 204
		listener.MountPublic(nethttp.MethodGet+" "+prefix,nethttp.HandlerFunc(e.one))
		listener.MountPermission("POST /b","book:edit",nethttp.HandlerFunc(e.two))
	}
	listener.MountAuthenticated("GET /c",nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request){e.one(w,r)}))
	listener.MountAuthScheme("GET /{key}","customer","view",nethttp.HandlerFunc(e.one))
	listener.MountPublic(dynamic,nethttp.HandlerFunc(e.one))
}
`
	write(t, dir, file, []byte(code))
	write(t, dir, "internal/web/special.go", []byte(`//go:build optional

package web
import ("github.com/forgeplex/appkit";"net/http")
func extra(r *appkit.Registry,h http.Handler){r.MountPublic("GET /d",h)}
`))
	const test = "internal/web/read_test.go"
	write(t, dir, test, []byte(`package web
import "os"
func read(){ _,_=os.ReadFile("routes.go") }
`))
	run(t, dir, "mod", "tidy")
	read := func(name string) []byte {
		t.Helper()
		x, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	if _, err := PlanHTTPMigration(t.Context(), dir, "-bad"); err == nil {
		t.Fatal("accepted option injection")
	}
	preview, err := PlanHTTPMigration(t.Context(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.HTTP) != 6 || preview.HTTP[5].Reason == "" || preview.HTTP[4].Reason == "" || preview.HTTP[0].Service == "" || preview.HTTP[0].Service != preview.HTTP[1].Service || string(read(file)) != code {
		t.Fatal(preview.HTTP)
	}
	if readers := preview.SourceReaders; len(readers) != 1 || readers[0].Test != test || readers[0].Source != file {
		t.Fatal(readers)
	}
	plan, err := PlanHTTPMigration(t.Context(), dir, "optional")
	if err != nil {
		t.Fatal(err)
	}
	if plan.HTTP[5].Service == "" || plan.Digest == preview.Digest || plan.AlreadyApplied {
		t.Fatal(plan.HTTP)
	}
	write(t, dir, file, []byte(code+"\n"))
	if _, err := workspace.Apply(t.Context(), dir, plan.Plan); err == nil {
		t.Fatal("applied stale plan")
	}
	write(t, dir, file, []byte(code))
	next, err := PlanHTTPMigration(t.Context(), dir, "optional")
	if err != nil || next.Digest != plan.Digest {
		t.Fatal(next.Digest, err)
	}
	if _, err := workspace.Apply(t.Context(), dir, next.Plan); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	if err := FormatSources(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	if b := string(read(file)); !strings.Contains(b, "if enabled {") || !strings.Contains(b, "listener.MountPublic(dynamic,") || strings.Contains(b, "book:edit") {
		t.Fatal(b)
	}
	if b := read("internal/web/" + adapterFile); bytes.Count(b, []byte("// @route")) != 2 || !bytes.Contains(b, []byte("book:edit")) {
		t.Fatal(string(b))
	}
	if !strings.Contains(string(read(test)), `os.ReadFile("routes.go")`) {
		t.Fatal("edited downstream tests")
	}
	run(t, dir, "test", "-mod=readonly", "./internal/web")
	run(t, dir, "test", "-mod=readonly", "-tags=optional", "./internal/web")
	again, err := PlanHTTPMigration(t.Context(), dir, "optional")
	if err != nil || !again.AlreadyApplied || len(again.Changes) != 0 || len(again.HTTP) != 1 || again.HTTP[0].Reason == "" {
		t.Fatal(err, again.HTTP)
	}
}

// The local switch can select paths but cannot grant a new protocol or
// automatically replace an application lifecycle.
func TestForwardedProtocolHints(t *testing.T) {
	table := protocolIndex{
		{Module: "example.org/notes", Expose: "notes.Both"}: {
			{Pattern: "GET /a", Public: true}, {Pattern: "GET /b", Public: true},
		},
		{Module: "example.org/notes", Expose: "notes.Receive"}: {
			{Pattern: "POST /hook", Scheme: "signed", Policy: "notify"},
		},
	}
	for _, x := range [][]string{{"GET /a"}, {"GET /other"}, {"POST /hook"}, {"GET /b", "GET /a", "GET /a"}} {
		if len(table.match(x, true)) != 0 {
			t.Fatal(x)
		}
	}
	if got := table.match([]string{"GET /b", "GET /a"}, true); len(got) != 1 || got[0].Expose != "notes.Both" {
		t.Fatal(got)
	}
	table[ProtocolReference{Module: "example.org/other", Expose: "other.More"}] = []gen.Binding{{Pattern: "GET /a", Public: true}}
	if got := table.match([]string{"GET /b", "GET /a"}, true); len(got) != 0 {
		t.Fatal(got)
	}
	dir := webFixture(t)
	const code = `package web
import ("net/http";"github.com/forgeplex/appkit")
func forward(r *appkit.Registry,m,other appkit.RouteMeta,h http.Handler){
	switch m.Pattern {
	case "POST /hook":
		r.MountAuthScheme(m.Pattern,m.AuthScheme,m.AuthPolicy,h)
	case "POST /extra":
		r.MountAuthScheme(other.Pattern,m.AuthScheme,m.AuthPolicy,h)
	}
}
`
	write(t, dir, "internal/web/routes.go", []byte(code))
	run(t, dir, "mod", "tidy")
	pkgs, err := packages.Load(&packages.Config{Dir: dir, Mode: packages.LoadSyntax, Env: append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")}, "./internal/web")
	if err != nil || len(pkgs) != 1 || len(pkgs[0].Syntax) != 1 {
		t.Fatalf("load %v %v", err, pkgs)
	}
	q := pkgs[0]
	var sites []*HTTPMigrationSite
	for _, n := range []int{6, 8} {
		sites = append(sites, &HTTPMigrationSite{MountCandidate: MountCandidate{File: "internal/web/routes.go", Line: n, Column: 5, Call: "MountAuthScheme"}})
	}
	var routes []gen.HTTPRoute
	out, err := rewriteHTTP(q, q.Syntax[0], []byte(code), sites, &routes, func() protocolIndex { return table }, nil)
	if err != nil || out != nil || len(routes) > 0 || len(sites[0].Suggestions) != 1 || len(sites[1].Suggestions) != 0 {
		t.Fatal(err, *sites[0], *sites[1])
	}
}

func TestMigrationRetainsEvaluationAndConfiguration(t *testing.T) {
	dir := webFixture(t)
	const file = "internal/web/install.go"
	const policy = "internal/policy/action.go"
	write(t, dir, "internal/web/aaa.go", []byte("//go:build ignore\n\npackage codegen\n"))
	write(t, dir, "internal/flag/flag.go", []byte("package flag\nvar Active bool\nfunc Mark()bool{Active=true;return true}\n"))
	write(t, dir, policy, []byte(`package policy
import "example.org/shop/internal/flag"
const Action="store:read"
var registered=flag.Mark()
`))
	write(t, dir, "internal/web/standard.go", []byte("//go:build !other\n\npackage web\nconst policyName=\"store:list\"\n"))
	write(t, dir, "internal/web/other.go", []byte("//go:build other\n\npackage web\nconst policyName=\"store:update\"\n"))
	write(t, dir, file, []byte(`package web
import ("net/http"; "example.org/shop/internal/policy")
type endpoint struct { calls int }
func(h *endpoint) first(http.ResponseWriter,*http.Request){h.calls++}
func(h *endpoint) second(http.ResponseWriter,*http.Request){h.calls++}
func(h *endpoint) ServeHTTP(http.ResponseWriter,*http.Request){h.calls++}
type router struct { set func(); codes string }
func(r *router)MountPublic(pattern string,h http.Handler){
	h.(http.HandlerFunc).ServeHTTP(nil,nil)
	r.set()
}
func(r *router)MountPermission(pattern, code string,h http.Handler){r.codes += code}
func test()bool{
	a,b:=&endpoint{},&endpoint{}
	h:=a
	r:=&router{set:func(){h=b}}
	mountBindRouteHTTP:=func(*router,http.Handler){}
	_=mountBindRouteHTTP
	r.MountPublic("GET /first",http.HandlerFunc(h.first))
	r.MountPublic("GET /second",http.HandlerFunc(h.second))
	r.MountPublic("GET /third",http.HandlerFunc(h.ServeHTTP))
	r.MountPermission("GET /items",policy.Action,http.NotFoundHandler())
	r.MountPermission("GET /settings",policyName,http.NotFoundHandler())
	r.MountPermission("TRACE /other","custom",http.NotFoundHandler())
	return a.calls==1 && b.calls==2 && r.codes=="store:read"+policyName+"custom"
}
`))
	write(t, dir, "internal/web/web_test.go", []byte(`package web
import ("testing";"example.org/shop/internal/flag")
func TestRun(t *testing.T){if !flag.Active || !test(){t.Fatal("registration semantics changed")}}
`))
	run(t, dir, "mod", "tidy")
	plan, err := PlanHTTPMigration(t.Context(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.HTTP) != 6 || plan.HTTP[4].Reason == "" || plan.HTTP[5].Reason == "" {
		t.Fatal(plan.HTTP)
	}
	for _, x := range plan.HTTP[:4] {
		if x.Service == "" {
			t.Fatal(x)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, policy))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, policy, bytes.ReplaceAll(raw, []byte("store:read"), []byte("store:edit")))
	if _, err := workspace.Apply(t.Context(), dir, plan.Plan); err == nil {
		t.Fatal("applied stale imported permissions")
	}
	write(t, dir, policy, raw)
	if _, err := workspace.Apply(t.Context(), dir, plan.Plan); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "./internal/web")
	run(t, dir, "test", "-tags=other", "./internal/web")
}

func TestMigrationDoesNotOverwriteOutputs(t *testing.T) {
	dir := webFixture(t)
	write(t, dir, "internal/web/routes.go", []byte(`package web
import("net/http";"github.com/forgeplex/appkit")
func Register(r *appkit.Registry,h http.Handler){r.MountPublic("GET /from-src",h)}
`))
	run(t, dir, "mod", "tidy")
	for name, content := range map[string]string{
		"internal/web/" + adapterFile: `// Code generated by another tool. DO NOT EDIT.
package web
import("net/http";"github.com/forgeplex/appkit")
func Other(r *appkit.Registry,h http.Handler){r.MountPublic("GET /from-other",h)}
`,
		"http/internal-web.appkit": `syntax="v2"
@server(adapter:"internal/other") service Other{@public @handler Display get /other}
`,
	} {
		write(t, dir, declaration, []byte(strings.Replace(fleet, "[internal/web]", "[internal/web, internal/other]", 1)))
		write(t, dir, name, []byte(content))
		_, err := PlanHTTPMigration(t.Context(), dir, "")
		if err == nil || !strings.Contains(err.Error(), "migration output already exists") {
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}
