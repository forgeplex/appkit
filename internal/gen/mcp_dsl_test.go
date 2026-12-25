package gen

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPAndTypedStreams(t *testing.T) {
	const name = "http/tools.appkit"
	src := []byte(`syntax = "v2"
import "example.org/issue"
type Input struct { ID string }
type Issue struct { Title string }
@server(adapter:"internal/app" protocol:"mcp" prefix:/tools)
service Tools {
 @authenticated @mcp(tool:"create_issue",desc:"创建工单") @handler Create post /create (Input) returns (Issue)
 @mcp(tool:"get_issue") @expose issue.GetIssue
 @mcp(resource:"issue://{id}") @expose issue.GetIssue
 @authenticated @mcp(resource:"local://{id}",desc:"查询",mime:"application/json") @handler Read (Input) returns (Issue)
}
@server(adapter:"internal/app") service Streams {
 @public @handler Watch get /watch (Input) returns (sse Issue)
 @public @handler Tail get /tail returns (sse Issue)
 @public @handler Chat get /chat (Input) returns (websocket Issue)
 @public @handler Raw get /raw returns (websocket)
 @public @handler Events get /events returns (sse)
}
`)
	clean, err := FormatDSL(name, src)
	if err != nil {
		t.Fatal(err)
	}
	again, err := FormatDSL(name, clean)
	if err != nil || !bytes.Equal(clean, again) {
		t.Fatalf("%v\n%s", err, again)
	}
	set, err := ParseHTTP(name, clean)
	if err != nil {
		t.Fatal(err)
	}
	items := set.MCPRoutes()
	if len(items) != 4 || items[0].MCPDesc != "创建工单" || items[1].Expose != "issue.GetIssue" || items[2].MCPResource != "issue://{id}" || items[3].MCPMime != "application/json" {
		t.Fatalf("%+v", items)
	}
	doc, err := (HTTPDocument{Name: "test", Adapters: []HTTPSet{set}}).Render()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"/tools":`, `tool: "create_issue"`, `resource: "issue://{id}"`, `x-appkit-message-type: "Issue"`, `x-appkit-websocket-input: "Input"`} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("missing %s in %s", want, doc)
		}
	}
	set.Package = "app"
	set.Constructor = &HandlerConstructor{}
	code, err := RenderAdapterGo(set)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "adapter.go", code, parser.AllErrors); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`MountAuthenticated("POST /tools", httpserver.NewMCPHandler(`, `NewTypedMCPTool[Input, Issue]("create_issue", "创建工单", h.Create)`, `[]httpserver.MCPResource`, `NewTypedSSEHandler[Input, Issue]`, `NewTypedSSEHandler[struct{}, Issue]`, `NewTypedWSHandler[Input, Issue](nil, h.Chat)`, `http.HandlerFunc(h.Raw)`, `http.HandlerFunc(h.Events)`} {
		if strings.Count(string(code), want) != 1 {
			t.Errorf("expected once %s in %s", want, code)
		}
	}
	dir := t.TempDir()
	adapter, handler := filepath.Join(dir, "adapter.go"), filepath.Join(dir, "handler.go")
	if err := os.WriteFile(adapter, code, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(handler, []byte(`package app
import ("context";"net/http")
type Handler struct{}
func NewHandler()*Handler{return &Handler{}}
func (*Handler) Create(context.Context,Input)(Issue,error){return Issue{},nil}
func (*Handler) Read(context.Context,Input)(Issue,error){return Issue{},nil}
func (*Handler) Watch(context.Context,Input,func(Issue)error)error{return nil}
func (*Handler) Tail(context.Context,struct{},func(Issue)error)error{return nil}
func (*Handler) Chat(context.Context,<-chan Input,func(Issue)error)error{return nil}
func (*Handler) Raw(http.ResponseWriter,*http.Request){}
func (*Handler) Events(http.ResponseWriter,*http.Request){}
`), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "test", adapter, handler).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestMCPExposeOnly(t *testing.T) {
	const name = "http/tools.appkit"
	src := []byte(`syntax="v2" import "example.org/issue"
 @server(protocol:"mcp") service Tools { @mcp(tool:"get") @expose issue.GetIssue }`)
	clean, err := FormatDSL(name, src)
	if err != nil {
		t.Fatal(err)
	}
	set, err := ParseHTTP(name, clean)
	if err != nil || set.LocalHandlers() || set.Adapter != "" || set.Routes[0].Pattern() != "POST /mcp" {
		t.Fatal(err, set)
	}
}

func TestRejectInvalidMCPAndStreams(t *testing.T) {
	const header = `syntax="v2" type Input struct { ID string } @server(adapter:"internal/app" protocol:"mcp") service Tools { `
	const tool = `@public @mcp(tool:"get") @handler Get (Input) returns (Input) `
	const resource = `@public @mcp(resource:"issue://{id}") @handler Read (Input) returns (Input) `
	http := strings.Replace(header, `"mcp"`, `""`, 1)
	for _, src := range []string{
		http + tool, header + tool + tool, header + resource + resource,
		header + strings.Replace(tool, `tool:"get"`, `tool:"get",resource:"uri"`, 1),
		header + strings.Replace(tool, `"get"`, `""`, 1),
		strings.Replace(header, `"mcp"`, `"other"`, 1) + tool,
		header + tool + strings.Replace(resource, "@public", "@authenticated", 1),
		http + `@public @handler Get get /get returns (sse Unknown)`,
		http + `@public @handler Get get /get returns (websocket Unknown)`,
	} {
		if _, err := ParseHTTP("http/tools.appkit", []byte(src+"}")); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}

func TestMCPGeneratedStructPreservesValidationTags(t *testing.T) {
	src := []byte(`syntax = "v2"
type SecretInput struct {
	ID    string ` + "`json:\"id\" validate:\"uuid\"`" + `
	Token string ` + "`json:\"token\" validate:\"min_length=4,max_length=32\" sensitive:\"true\"`" + `
}
type Out struct {
	ID string ` + "`json:\"id\" validate:\"uuid\"`" + `
}
@server(adapter: "internal/app" protocol: "mcp" prefix: /mcp)
service Tools {
	@public
	@mcp(tool: "create", desc: "create item")
	@handler Create (SecretInput) returns (Out)
}
`)
	set, err := ParseHTTP("http/tools.appkit", src)
	if err != nil {
		t.Fatal(err)
	}
	set.Package = "app"
	set.Constructor = &HandlerConstructor{}
	code, err := RenderAdapterGo(set)
	if err != nil {
		t.Fatal(err)
	}
	text := string(code)
	for _, want := range []string{`validate:"uuid"`, `validate:"min_length=4,max_length=32"`, `sensitive:"true"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("generated adapter missing tag %s:\n%s", want, text)
		}
	}
}

func TestMCPPerToolPermissions(t *testing.T) {
	src := []byte(`syntax = "v2"
type Req struct {
	ID string ` + "`json:\"id\" validate:\"uuid\"`" + `
}
type Out struct {
	ID string ` + "`json:\"id\" validate:\"uuid\"`" + `
}
@server(adapter: "internal/app" protocol: "mcp" prefix: /mcp)
service Tools {
	@permission("issue:create")
	@mcp(tool: "create_issue", desc: "create")
	@handler Create (Req) returns (Out)

	@permission("issue:read")
	@mcp(tool: "get_issue", desc: "read")
	@handler Get (Req) returns (Out)

	@permission("issue:read")
	@mcp(resource: "issue://{id}")
	@handler Read (Req) returns (Out)
}
`)
	set, err := ParseHTTP("http/tools.appkit", src)
	if err != nil {
		t.Fatal(err)
	}
	set.Package = "app"
	set.Constructor = &HandlerConstructor{}
	code, err := RenderAdapterGo(set)
	if err != nil {
		t.Fatal(err)
	}
	text := string(code)
	for _, want := range []string{
		`routes.MountAuthenticated("POST /mcp"`,
		`.WithAuthorize(func(ctx context.Context) error { return (appkit.PermissionDecl{Code: "issue:create"}).Authorize(ctx) })`,
		`.WithAuthorize(func(ctx context.Context) error { return (appkit.PermissionDecl{Code: "issue:read"}).Authorize(ctx) })`,
		`Authorize: func(ctx context.Context) error { return (appkit.PermissionDecl{Code: "issue:read"}).Authorize(ctx) }`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s in:\n%s", want, text)
		}
	}
}

func TestMCPDocumentationExample(t *testing.T) {
	for _, path := range []string{"../../docs/DSL.md", "../../skills/appkit/references/dsl-cheatsheet.md"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, section, found := strings.Cut(string(raw), "### MCP ")
		if !found {
			t.Fatalf("%s missing MCP section", path)
		}
		_, block, found := strings.Cut(section, "```text\n")
		if !found {
			t.Fatalf("%s missing MCP text example", path)
		}
		src, _, found := strings.Cut(block, "\n```")
		if !found {
			t.Fatalf("%s unterminated MCP example", path)
		}
		set, err := ParseHTTP("http/mcp.appkit", []byte(src))
		if err != nil {
			t.Fatalf("%s invalid MCP DSL example: %v", path, err)
		}
		set.Package = "mcp"
		set.Constructor = &HandlerConstructor{}
		if _, err := RenderAdapterGo(set); err != nil {
			t.Fatalf("%s failed to render MCP adapter: %v", path, err)
		}
	}
}
