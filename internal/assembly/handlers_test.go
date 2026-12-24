package assembly

import (
	"errors"
	"github.com/forgeplex/appkit/internal/manifest"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const viewSources = `syntax = "v2"
@server (adapter: "internal/web")
service Library {
    @public @handler List get /books
}
@server (adapter: "internal/web" when: Preview)
service Pages {
    @public @handler Page get /preview
}
@server (adapter: "internal/web")
service Public {
    @public @handler List get /items
}
@server (adapter: "internal/web" when: Preview)
service Assets {
    @public @handler Icon get /icon
}
`

func TestAutoHandlers(t *testing.T) {
	dir := webFixture(t)
	cfg := strings.Replace(fleet, "requestGuard: true", "handlers: [{adapter: internal/web, module: library, surface: site}, {adapter: internal/assets, module: library, surface: site}]", 1)
	cfg = strings.Replace(cfg, "[internal/web]", "[internal/web, internal/assets]", 1)
	write(t, dir, declaration, []byte(cfg))
	write(t, dir, "http/books.appkit", []byte(viewSources))
	write(t, dir, "http/static.appkit", []byte(`syntax = "v2"
@server (adapter:"internal/assets")
service Assets {
 @public @handler ServeHTTP get /files
}
`))
	write(t, dir, "internal/assets/asset.go", []byte(`package assets
import "net/http"
type Handler struct{}
func NewHandler()*Handler{return &Handler{}}
func(*Handler)ServeHTTP(w http.ResponseWriter,r *http.Request){w.WriteHeader(204)}
`))
	write(t, dir, "internal/web/routes.go", []byte(`package web
import("errors";web "net/http";"strings")
type Input struct{ Mode string; Built,Checked int; Native web.Handler }
type Handler struct{
  Page web.Handler
  Icon web.HandlerFunc
  Options *Input
}
func NewHandler(opt *Input, r *strings.Reader)(*Handler,error){
 opt.Built++
 if opt.Mode=="error"{return nil,errors.New("bad options")}
 if opt.Mode=="nil"{return nil,nil}
 if r.Len()!=3{panic("wrong reader")}
 return &Handler{Options:opt,Page:opt.Native,Icon:func(w web.ResponseWriter,r *web.Request){w.WriteHeader(204)}},nil
}
func(h *Handler)Preview()bool{h.Options.Checked++;return h.Options.Mode=="on"}
func(h *Handler)List(w web.ResponseWriter,r *web.Request){w.WriteHeader(203)}
`))
	if err := FormatSources(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{false, true, false, true} {
		if err := Generate(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
	// No downstream routing helpers survive in either projection.
	for _, name := range []string{"internal/web/" + adapterFile, "cmd/editor/main.go"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "mountLibraryHTTP") || strings.Contains(string(b), "RegisterRoutes") {
			t.Fatalf("old entry in %s", name)
		}
	}
	write(t, dir, "cmd/editor/handlers_test.go", []byte(`package main
import(
 "context"; "errors"; "net/http"; "net/http/httptest"; "strings"; "testing"
 "example.org/shop/internal/web"
 "github.com/forgeplex/appkit"
)
type native struct{}
func(*native)ServeHTTP(w http.ResponseWriter,r *http.Request){w.WriteHeader(202)}
func TestHandlers(t *testing.T) {
 for _,mode:=range []string{"on","off","error","nil","missing","field","restricted","filtered","duplicate","undeclared","migrate","absent","cycle","owner-error"}{
 t.Run(mode,func(t *testing.T){
   in:=&web.Input{Mode:mode}
   if mode=="on"{in.Native=&native{}}
   if mode=="field"{in.Mode="on"}
   m:=appkit.ModuleFunc("library",func(reg *appkit.Registry)error{
    if mode=="owner-error"{return errors.New("owner failed")}
    reg.Setup(func(context.Context)error{
     if mode=="missing"{return nil}
     if mode=="cycle"{
       appkit.Provide(reg,func(r *appkit.Registry)(*web.Input,error){
        _,e:=appkit.Resolve[*web.Handler](r);return in,e
       })
     }else{appkit.ProvideValue(reg,in)}
     if mode=="duplicate"{appkit.ProvideValue(reg,&web.Handler{})}
     return nil
    })
    return nil
   })
   if mode=="restricted"{m=appkit.WithoutHTTP(m)}
   other:=appkit.ModuleFunc("other",func(r *appkit.Registry)error{appkit.ProvideValue(r,strings.NewReader("abc"));return nil})
   modules:=[]appkit.Module{m,other}
   if mode=="absent"{modules=modules[1:]}
   opts:=[]appkit.Option{appkit.Headless()}
   if mode!="undeclared"{opts=append(opts,appkit.Surface("site","127.0.0.1:0",appkit.SurfaceSecurityMode(appkit.SecurityMixed),appkit.SurfaceProbes(false)))}
   if mode=="filtered"{opts=append(opts,appkit.Target("other"))}
   a:=newHTTPApp(modules,opts...)
   if mode=="migrate"{
      if err:=a.Migrate(t.Context());err!=nil||in.Built!=0{t.Fatal(err,in.Built)}
      return
   }
   err:=a.BuildHandlers(t.Context())
   switch mode{
   case "error","nil","missing","field","duplicate","undeclared","cycle","owner-error":
      if err==nil{t.Fatal("expected startup failure")}
      if mode=="missing"&&!errors.Is(err,appkit.ErrNotProvided){t.Fatal(err)}
      for k,v:=range map[string]string{"field":"nil Handler.Page","error":"bad options","cycle":"依赖循环","owner-error":"owner failed"}{
         if mode==k&&!strings.Contains(err.Error(),v){t.Fatal(err)}
      }
      return
   }
   if err!=nil{t.Fatal(err)}
   routes:=a.SurfaceRoutes("site")
   if mode=="filtered"||mode=="restricted"||mode=="absent"{
     if len(routes)!=0||in.Built!=0||in.Checked!=0{t.Fatal(routes,in)}
     return
   }
   if len(a.SurfaceRoutes(""))!=0||in.Built!=1||in.Checked!=1{t.Fatal(a.Routes(),in)}
   expected:=[]string{"/books","/items","/files"}
   if mode=="on"{expected=[]string{"/books","/preview","/items","/icon","/files"}}
   if len(routes)!=len(expected){t.Fatal(routes)}
   for i,path:=range expected{
    if routes[i].Pattern!="GET "+path||routes[i].Surface!="site"||routes[i].Module!="library"{t.Fatal(routes[i])}
    w:=httptest.NewRecorder()
    a.SurfaceHandler("site").ServeHTTP(w,httptest.NewRequest("GET",path,nil))
    want:=map[string]int{"/books":203,"/preview":202,"/items":203,"/icon":204,"/files":204}
    if w.Code!=want[path]{t.Errorf("%s got %d",path,w.Code)}
   }
 })
 }
}
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", "-v", "./cmd/editor")
}

func TestHandlerDeclarationDiagnostics(t *testing.T) {
	dir := webFixture(t)
	cfg := strings.Replace(fleet, "tasks: true", "tasks: true, handlers: [{adapter: internal/web, module: lib}]", 1)
	write(t, dir, "http/books.appkit", []byte(viewSources))
	const valid = "package web\ntype Handler struct{}\nfunc NewHandler()*Handler{return &Handler{}}\n"
	for _, tt := range []struct{ name, cfg, handler, dsl, why string }{
		{"unselected", fleet, valid, viewSources, "handlers"},
		{"owner", strings.Replace(cfg, ", module: lib", "", 1), valid, viewSources, "module"},
		{"no ctor", cfg, "package web", viewSources, "NewHandler"},
		{"duplicate", cfg, valid + "func NewHandler()*Handler{return nil}", viewSources, "one NewHandler"},
		{"constructor results", cfg, "package web;func NewHandler()(v,e *Handler){return}", viewSources, "NewHandler"},
		{"same type", cfg, "package web;func NewHandler(a,b *Service)*Handler{return nil}", viewSources, "repeated dependency"},
		{"registry", cfg, `package web;import kit "github.com/forgeplex/appkit";func NewHandler(*kit.Registry)*Handler{return nil}`, viewSources, "dependency"},
		{"self", cfg, "package web;func NewHandler(*Handler)*Handler{return nil}", viewSources, "named dependency"},
		{"conflict", cfg, valid, strings.Replace(viewSources, "/preview", "/books", 1), "/books"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			write(t, dir, declaration, []byte(tt.cfg))
			write(t, dir, "http/books.appkit", []byte(tt.dsl))
			write(t, dir, "internal/web/routes.go", []byte(tt.handler))
			err := Generate(t.Context(), dir, false)
			if err == nil || !strings.Contains(err.Error(), tt.why) {
				t.Fatalf("want %q, got %v", tt.why, err)
			}
			if _, err = os.Stat(filepath.Join(dir, "internal/web", adapterFile)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("wrote invalid output", err)
			}
		})
	}
	for _, v := range []string{"handlers: null", "handlers: []", "handlers: [null]", "handlers: [{adapter: internal/web, module: null}]", "handlers: [{adapter: internal/web, surface: /}]", "handlers: [{adapter: internal/web, module: all}]", "handlers: [{adapter: internal/web}, {adapter: internal/web}]", "assembly: null", "assembly: internal/web"} {
		if _, err := manifest.ParseV2([]byte(strings.Replace(fleet, "requestGuard: true", v, 1))); err == nil {
			t.Errorf("accepted %s", v)
		}
	}
}

func TestInspectHandlerSelection(t *testing.T) {
	before, after := webFixture(t), webFixture(t)
	for _, dir := range []string{before, after} {
		write(t, dir, "http/books.appkit", []byte(viewSources))
		write(t, dir, "internal/web/routes.go", []byte("package web; type Handler struct{};func NewHandler()*Handler{return &Handler{}}"))
	}
	write(t, after, declaration, []byte(strings.Replace(fleet, "tasks: true", "tasks: true, handlers: [{adapter: internal/web, module: library, surface: site}]", 1)))
	write(t, after, "http/books.appkit", []byte(strings.Replace(viewSources, "@public @handler Page", "@middleware(Member) @authenticated @handler Page", 1)))
	inv, err := InspectMigration(t.Context(), before, "", after, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Baseline.Adapters) != 4 || inv.Candidate == nil || len(inv.Candidate.Adapters) != 4 {
		t.Fatal(inv)
	}
	r := inv.Candidate.Adapters[1]
	if !r.Authenticated || r.When != "Preview" || len(r.Middleware) != 1 || r.Middleware[0] != "Member" {
		t.Fatal(r)
	}
	if len(inv.Changes) != 2 || inv.Changes[0].Adapter != "internal/web" || inv.Changes[1].Target != "shop" {
		t.Fatal(inv.Changes)
	}
}
