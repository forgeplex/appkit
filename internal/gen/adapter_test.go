package gen

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestAdapterRoundTrip(t *testing.T) {
	src := []byte(`syntax = "v2"
import (
  "time"
  catalog "example.org/domain-catalog"
)
type View struct { ID string }
type Input struct { ID string At *time.Time }
@server (adapter:"internal/web" prefix:/v1)
@middleware(Trace)
service Web {
 @doc "Lookup\nres: 200 View"
 @middleware(Check)
 @permission("catalog:read")
 @handler Lookup get /products/{id} (Input) returns (View)
 @scheme("signed", "notify") @handler Raw post "/hooks/{key...}"
 @public @handler Static any "/"
}
@server (adapter:"internal/web") service Exports { @expose catalog.Notify }
`)
	const name = "http/web.appkit"
	clean, err := FormatDSL(name, src)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := FormatDSL(name, clean)
	if err != nil || !bytes.Equal(clean, repeat) {
		t.Fatal(err, string(repeat))
	}
	s, err := ParseHTTP(name, clean)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Types) != 2 || len(s.Imports) != 1 || len(s.Routes) != 4 || s.Routes[0].Bind["id"] != "path.id" || s.Routes[0].Bind["at"] != "query.at" || s.Routes[2].Pattern() != "/v1/" || s.Routes[3].Expose != "catalog.Notify" {
		t.Fatalf("%+v", s)
	}
	if got := strings.Join(s.Routes[0].Middleware, ","); got != "Trace,Check" {
		t.Fatal(got)
	}
}

func TestInvalidAdapter(t *testing.T) {
	base := `syntax = "v2"
type Query struct { ID string }
type View struct { Item string }
@server (adapter:"internal/web")
service Example { `
	for _, r := range []string{
		"@handler Read get /a", "@public @authenticated @handler X get /a",
		"@internal @handler X get /a", "@permission(\"\") @handler X get /a",
		"@scheme(\"signed\",\"\") @handler X post /a",
		"@handler catalog.Read get /a", "@public @handler catalog.Read get /a",
		"@expose unknown.Route", "@public @handler _ get /a",
		"@public @handler Get get /a @public @handler Two get /a",
		"@public @handler Get get /a/{id} @public @handler Two get /a/{slug}",
		"@public @handler Get get /a @public @handler Get get /b returns (View)",
		"@public @handler Get get /a/{id} returns (View)",
		"@public @handler Get get /a (Query) returns (View) {id=body.id}",
		"@public @handler Get post /a (Missing) returns (View)",
		"@public @handler Get get /a (Query) returns (Missing)",
		"@public @handler Get get /a (Query) returns (View) {id=query.id extra=query.other}",
		"@public @handler Get any /a (Query) returns (View)",
		"@public @handler Get get /a (Query) returns (View) {id=path.id}",
		"@middleware(Check,Check) @authenticated @handler X get /a",
		"@public @handler Get get /a } @server(adapter:\"internal/web\") service More{ @public @handler Get get /item returns (View)",
		"@public @handler Get get /a } @server(adapter:\"internal/web\") service Example{ @public @handler Item get /item",
	} {
		if _, err := ParseHTTP("http/invalid.appkit", []byte(base+r+"}")); err == nil {
			t.Errorf("accepted %s", r)
		}
	}
	for _, s := range []string{
		`@server (auth: staff adapter:"internal/web") service Web { @public @handler X get / }`,
		`@server (adapter:"internal/web") service Web { @public @handler X get /x } @server(auth:staff) service user { @handler shop.Read get /x }`,
		`import "example.org/files" @server (adapter:"internal/web" prefix:/files) service Web { @expose files.Download }`,
		`import "example.org/files" @server (adapter:"internal/web") service Web { @middleware(Check) @expose files.Download }`,
		`import "example.org/files" @server (adapter:"internal/web") service Web { @expose files.Download @public @handler Get get /x }`,
		`import "example.org/files" @server (adapter:"internal/web") service Web { @expose files.Download @expose files.Download }`,
		`type View struct { Secret string ` + "`" + `sensitive:"true"` + "`" + ` } @server(adapter:"internal/web") service Web {@public @handler Read get /x returns (View)}`,
	} {
		if _, err := ParseHTTP("http/invalid.appkit", []byte("syntax = \"v2\"\n"+s)); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestSystemHTTPDocumentation(t *testing.T) {
	doc, err := os.ReadFile("../../docs/DSL.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(doc), "### System 自有接口和已发布的域协议")
	if !found {
		t.Fatal("missing System HTTP example")
	}
	_, block, _ := strings.Cut(section, "```text\n")
	src, _, _ := strings.Cut(block, "\n```")
	set, err := ParseHTTP("http/web.appkit", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Routes) != 3 || set.Routes[0].Expose != "catalog.Notify" || set.Routes[1].Bind["locale"] != "query.locale" || set.Routes[2].Pattern() != "GET /v1/events" {
		t.Fatal(set.Routes)
	}
	set.Package = "web"
	set.Constructor = &HandlerConstructor{}
	out, err := RenderAdapterGo(set)
	if err != nil || !bytes.Contains(out, []byte("h.CheckWorkspace")) {
		t.Fatal(err, string(out))
	}
}

func TestAdapterWireKeywordsAndNamedChecks(t *testing.T) {
	const header = `syntax="v2"
type Params struct { Type string }
type Result struct { Title string }
@server(adapter:"internal/web") service Shop {
`
	const first = `@middleware(Confirm) @public @handler Submit post /item (Params) returns (Result)
`
	const next = `@middleware(Limit) @authenticated @handler Read get /item/{type} (Params) returns (Result)
`
	for _, order := range []string{first + next, next + first} {
		set, err := ParseHTTP("http/web.appkit", []byte(header+order+`@public @handler List get /items (Params) returns (Result) }`))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range set.Routes {
			want := map[string]string{"Submit": "body.type", "Read": "path.type", "List": "query.type"}[r.Handler]
			if r.Bind["type"] != want {
				t.Fatal(r)
			}
		}
		set.Package = "web"
		set.Constructor = &HandlerConstructor{}
		body, err := RenderAdapterGo(set)
		if err != nil {
			t.Fatal(err)
		}
		src := string(body)
		for _, fragment := range []string{"AppKitRegisterHTTP", "checkConfirm := httpserver.Admit(nil, h.Confirm)", "checkLimit := httpserver.Admit(nil, h.Limit)", `"POST /item", checkConfirm(`, `"GET /item/{type}", checkLimit(`} {
			if !strings.Contains(src, fragment) {
				t.Fatalf("missing %s in %s", fragment, src)
			}
		}
	}
}
