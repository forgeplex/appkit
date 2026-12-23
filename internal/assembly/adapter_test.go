package assembly

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/contracttest"
	"github.com/forgeplex/appkit/internal/manifest"
)

func TestSystemAdapter(t *testing.T) {
	dir := webFixture(t)
	const src = "http/overview.appkit"
	write(t, dir, src, []byte(`syntax = "v2"
type Request struct { Account string Item string Limit *string }
type Result struct { Title string }
@server (adapter:"internal/web" prefix:/api)
service Overview {
 @doc "Show an item"
 @middleware(Check)
 @public
 @handler Show
 get /accounts/{account}/items/{item} (Request) returns (Result)
 @authenticated @handler raw post "/file/{name...}"
 @middleware(Limit)
 @public @handler Status get /status returns (Result)
 @public @handler Stream get /events
 @public @handler Socket get /socket
 @public @handler Change post /accounts/{account} (Request) returns (Result) { Account=path.account Item=body.name Limit=query.limit }
 @public @handler Invalid get /invalid returns (Result)
}
`))
	if err := FormatSources(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := FormatSources(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	p, err := manifest.ParseV2([]byte(fleet))
	if err != nil {
		t.Fatal(err)
	}
	inv, bindings, sites, err := InspectDeclarations(dir, p)
	if err != nil || inv.AdapterBindings != 7 || len(bindings) != 7 || len(sites) != 0 || !bindings[1].Authenticated {
		t.Fatal(inv, bindings, sites, err)
	}
	write(t, dir, "internal/web/app_test.go", []byte(`package web
import(
"context";"testing";"strings";"net/http";"net/http/httptest";"time";"bufio"
"github.com/coder/websocket"
"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/httpserver"
)
type handler struct{}
func(handler)Show(ctx context.Context,in Request)(Result,error){
 return Result{Title:in.Account+in.Item},nil
}
func(handler)Status(context.Context)(Result,error){return Result{Title:"ok"},nil}
func(handler)raw(w http.ResponseWriter,r *http.Request){panic("no identity")}
func(handler)Stream(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Content-Type","text/event-stream")
 w.Write([]byte("data: event\n\n"))
 if http.NewResponseController(w).Flush()==nil && r.Header.Get("X-Wait")!="" {<-r.Context().Done()}
}
func(handler)Socket(w http.ResponseWriter,r *http.Request){
 conn,err:=websocket.Accept(w,r,nil)
 if err!=nil{return}
 defer conn.CloseNow()
 conn.Write(r.Context(),websocket.MessageText,[]byte("ready"))
}
func(handler)Change(_ context.Context,in Request)(Result,error){
 title:=in.Account+in.Item
 if in.Limit!=nil{title+=*in.Limit}
 return Result{Title:title},nil
}
func(handler)Invalid(context.Context)(Result,error){return Result{},nil}
func TestMissingMiddleware(t *testing.T){
 allow:=func(context.Context,httpserver.AdmissionRequest)(httpserver.Permit,error){return httpserver.Permit{},nil}
 // The nil router would panic on any partial registration.
 for missing,checks:=range map[string]mountOverviewMiddleware{"Limit":{Check:allow},"Check":{Limit:allow}}{
   if err:=mountOverviewHTTP(nil,handler{},checks);err==nil||err.Error()!="missing middleware: "+missing{t.Fatal(missing,err)}
   m:=appkit.ModuleFunc("host",func(r *appkit.Registry)error{return mountOverviewHTTP(r,handler{},checks)})
   a:=appkit.New([]appkit.Module{m},appkit.Security(appkit.SecurityMixed))
   if err:=a.BuildHandlers(t.Context());err==nil||!strings.Contains(err.Error(),"missing middleware: "+missing){t.Fatal(missing,err)}
 }
}
func TestLive(t *testing.T){
 m:=appkit.ModuleFunc("host",func(r *appkit.Registry)error{
   return mountOverviewHTTP(r,handler{},mountOverviewMiddleware{
    Limit:func(ctx context.Context,r httpserver.AdmissionRequest)(httpserver.Permit,error){
     if r.Header("X-Deny")=="yes"{return httpserver.Permit{},httpserver.RejectJSON(429,[]byte("{}"))}
     return httpserver.Permit{},nil
    },
    Check:func(ctx context.Context,r httpserver.AdmissionRequest)(httpserver.Permit,error){
     if r.Header("X-Deny")=="yes"{return httpserver.Permit{},httpserver.RejectJSON(403,[]byte("{}"))}
     return httpserver.Permit{},nil
    },
   })
 })
 a:=appkit.New([]appkit.Module{m},appkit.Security(appkit.SecurityMixed))
 if err:=a.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 for _,c:=range []struct{method,path,deny string; code int; want string}{
   {"GET","/api/accounts/a/items/b","",200,"\"title\":\"ab\""},
   {"GET","/api/accounts/a/items/b","yes",403,"{}"},
   {"GET","/api/accounts/a/items/b?other=1","",422,""},
   {"GET","/api/status","",200,"\"title\":\"ok\""},
   {"GET","/api/status","yes",429,"{}"},
   {"POST","/api/file/a/b","",401,""},
   {"GET","/api/events","",200,"data: event\n\n"},
   {"GET","/api/invalid","",500,"INVALID_OUTPUT"},
 }{
   w:=httptest.NewRecorder()
   r:=httptest.NewRequest(c.method,c.path,nil)
   r.Header.Set("X-Deny",c.deny)
   a.Handler().ServeHTTP(w,r)
   if w.Code!=c.code||!strings.Contains(w.Body.String(),c.want){t.Errorf("%s got %d %s",c.path,w.Code,w.Body)}
 }
 for _,tc:=range []struct{body string;code int}{{"{\"name\":\"x\"}",200},{"{\"item\":\"x\"}",422},{"{\"name\":null}",422}}{
  w:=httptest.NewRecorder()
  r:=httptest.NewRequest("POST","/api/accounts/a?limit=b",strings.NewReader(tc.body))
  r.Header.Set("Content-Type","application/json")
  a.Handler().ServeHTTP(w,r)
  if w.Code!=tc.code || tc.code==200 && !strings.Contains(w.Body.String(),"\"title\":\"axb\""){t.Errorf("body: %d %s",w.Code,w.Body)}
 }
 server:=httptest.NewServer(a.Handler())
 defer server.Close()
 ctx,cancel:=context.WithTimeout(t.Context(),10*time.Second)
 defer cancel()
 req,err:=http.NewRequestWithContext(ctx,"GET",server.URL+"/api/events",nil)
 if err!=nil{t.Fatal(err)}
 req.Header.Set("X-Wait","yes")
 res,err:=server.Client().Do(req)
 if err!=nil{t.Fatal(err)}
 line,err:=bufio.NewReader(res.Body).ReadString('\n')
 res.Body.Close()
 if err!=nil||line!="data: event\n"||res.Header.Get("Content-Type")!="text/event-stream"{t.Fatal(line,err)}
 conn,_,err:=websocket.Dial(ctx,"ws"+strings.TrimPrefix(server.URL,"http")+"/api/socket",nil)
 if err!=nil {t.Fatal(err)}
 defer conn.CloseNow()
 kind,msg,err:=conn.Read(ctx)
 if err!=nil || kind!=websocket.MessageText || string(msg)!="ready" {t.Fatal(kind,string(msg),err)}
}
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", "./internal/web")
	if err := os.Remove(filepath.Join(dir, src)); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "internal/web", adapterFile)); !os.IsNotExist(err) {
		t.Fatal("stale HTTP output", err)
	}
}

func TestPublishedHTTP(t *testing.T) {
	const mod = "example.org/catalog"
	const file = "internal/module/module.go"
	a := &contractpin.Archive{Files: map[string][]byte{declaration: []byte("version: 2\nkind: domain\ndomain: catalog\nmodule: " + mod + "\n"), file: mark(file, []byte(`package module
func install(){
reg.MountPublic("GET /ping",api.NewLivenessHandler())
reg.MountPublic("GET /files",protocolHandler(&handlers.Files))
reg.MountAuthScheme("POST /send","partner","notify",protocolHandler(&handlers.Send))
reg.MountInternalService("GET /rpc",trigger)
reg.MountPublic("GET /stream",protocolHandler(&handlers.Stream))
reg.MountInternalService("POST /stream/close",protocolHandler(&handlers.Stream))
reg.MountInternalService("GET /recv",protocolHandler(&handlers.Mixed))
reg.MountAuthScheme("POST /recv","partner","notify",protocolHandler(&handlers.Mixed))
reg.MountUserProtocol("List","GET /list","catalog:read",protocolHandler(&handlers.List))
}
`))}}
	selected, err := publishedProtocols(mod, "catalog", a)
	if err != nil || len(selected) != 2 || !selected["Files"][0].Public || selected["Send"][0].Policy != "notify" {
		t.Fatal(selected, err)
	}
	if _, err := publishedProtocols(mod, "other", a); err == nil {
		t.Fatal("accepted wrong identity")
	}
	a.Files[file] = append(a.Files[file], '\n')
	if _, err := publishedProtocols(mod, "catalog", a); err == nil {
		t.Fatal("accepted altered module")
	}
}

func TestSystemExposesPinnedProtocols(t *testing.T) {
	dir := systemFixture(t)
	const module = "example.org/domain-docs"
	const file = "internal/module/module.go"
	const config = fleet + "modules:\n- path: " + module + "\n"
	const sig = `syntax = "v2"
import docs "example.org/domain-docs"
@server(adapter:"internal/web")
service Notifications {
 @expose docs.Observe
 @expose docs.Receive
}
`
	const src = "http/events.appkit"
	write(t, dir, declaration, []byte(config))
	write(t, dir, src, []byte(sig))
	const lock = "module example.org/shop\n\ngo 1.27.4\nrequire " + module + " v0.1.0\n"
	write(t, dir, "go.mod", []byte(lock))
	assets := map[string]string{declaration: "version: 2\nkind: domain\ndomain: docs\nmodule: " + module + "\n", file: string(mark(file, []byte(`package module
func install(){
	reg.MountPublic("GET /ready",api.NewLivenessHandler())
	reg.MountPublic("GET /docs",protocolHandler(&handlers.Observe))
	reg.MountAuthScheme("POST /inbox","partner","notify",protocolHandler(&handlers.Receive))
	reg.MountPublic("GET /extra",protocolHandler(&handlers.Extra))
	reg.MountInternalService("POST /internal",adapter)
	reg.MountUserProtocol("Lookup","GET /files","docs:read",protocolHandler(&handlers.Lookup))
}
`)))}
	contracttest.Pin(t, dir, module, "v0.1.0", assets)
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(dir, "internal/web", adapterFile))
	if err != nil || !bytes.Contains(source, []byte("NotificationsHTTP")) || !bytes.Contains(source, []byte(`"POST /inbox"`)) || bytes.Contains(source, []byte("GET /extra")) || bytes.Contains(source, []byte("/internal")) {
		t.Fatalf("%s %v", source, err)
	}
	p, err := manifest.ParseV2([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	inv, routes, remaining, err := InspectDeclarations(dir, p)
	if err != nil || len(routes) != 2 || inv.AdapterBindings != 2 || len(remaining) != 0 || routes[1].Expose != "docs.Receive" || routes[1].Policy != "notify" || routes[1].Source != src {
		t.Fatal(inv, routes, remaining, err)
	}
	for _, mut := range []string{"docs.Lookup", "docs.Liveness", "docs.Unknown"} {
		write(t, dir, src, []byte(strings.ReplaceAll(sig, "docs.Observe", mut)))
		if err := Generate(t.Context(), dir, false); err == nil {
			t.Fatal("exposed", mut)
		}
	}
	write(t, dir, src, []byte(sig))
	write(t, dir, declaration, []byte(fleet))
	if err := Generate(t.Context(), dir, false); err == nil {
		t.Fatal("accepted undeclared domain")
	}
	write(t, dir, declaration, []byte(config))
	write(t, dir, "go.mod", []byte(lock+"replace "+module+" => ./unpublished\n"))
	if err := Generate(t.Context(), dir, false); err == nil {
		t.Fatal("accepted unpinned replacement")
	}
	write(t, dir, "go.mod", []byte(lock))
	write(t, dir, "go.sum", nil)
	if err := Generate(t.Context(), dir, false); err == nil {
		t.Fatal("accepted missing checksum")
	}
}

func TestAdapterPathAndOwnership(t *testing.T) {
	dir := systemFixture(t)
	const file = "http/test.appkit"
	const src = `syntax = "v2"
@server (adapter:"internal/web") service View {
 @authenticated @handler View get /view
}
`
	for _, key := range []string{"internal/other", "internal/web/nested", "internal/web/../web", "cmd/shop", "internal/store"} {
		write(t, dir, file, []byte(strings.ReplaceAll(src, "internal/web", key)))
		if err := Generate(t.Context(), dir, false); err == nil {
			t.Fatalf("unexpected adapter %q", key)
		}
	}
	write(t, dir, file, []byte(src))
	write(t, dir, "http/again.appkit", []byte(src))
	if err := Generate(t.Context(), dir, false); err == nil {
		t.Fatal("two sources for the same adapter")
	}
	if err := os.Remove(filepath.Join(dir, "http/again.appkit")); err != nil {
		t.Fatal(err)
	}
	const dest = "internal/web/" + adapterFile
	write(t, dir, dest, []byte("package web\n"))
	if err := Generate(t.Context(), dir, false); err == nil {
		t.Fatal("overwrote handwritten file")
	}
}
