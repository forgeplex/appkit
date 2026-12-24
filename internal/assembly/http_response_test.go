package assembly

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

func TestGeneratedHTTPResponses(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/jobs\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", root)))
	set, err := gen.ParseHTTP("http/jobs.appkit", []byte(`syntax="v2"
type Input struct { Action string }
type Receipt struct { ID string Status string }
type Rejected struct { Message string }
type Blank struct {}
@server(adapter:"web") service Jobs {
 @public @handler Start post /jobs/{action} (Input) returns {
   200 (json Receipt) headers ("Cache-Control": "no-store")
   202 (json Receipt) headers ("Cache-Control": "no-store" "Location": string)
   204 (empty)
   409 (json Rejected)
 }
 @public @handler Read get /receipt returns (Receipt)
 @public @handler Blank get /blank returns (Blank)
 @public @handler Existing get /captured returns (native Receipt, ...) headers ("Location": string)
}`))
	if err != nil {
		t.Fatal(err)
	}
	set.Package, set.Constructor = "jobs", &gen.HandlerConstructor{}
	body, err := gen.RenderAdapterGo(set)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "appkit_http.gen.go", body)
	write(t, dir, "responses_test.go", []byte(`package jobs
import(
 "context";"net/http";"net/http/httptest";"testing";"strings"
 "github.com/forgeplex/appkit"
)
type Handler struct{}
func NewHandler()*Handler{return &Handler{}}
func(*Handler) Read(context.Context)(Receipt,error){return Receipt{ID:"abc",Status:"done"},nil}
func(*Handler) Blank(context.Context)(Blank,error){return Blank{},nil}
func(*Handler) Existing(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Location","/x")
 w.Header().Set("Content-Type","application/json")
 w.Write([]byte("{\"id\":\"abc\",\"status\":\"done\",\"extra\":true}"))
}
func(*Handler) Start(ctx context.Context,in Input)(JobsStartResponse,error){
 receipt:=&Receipt{ID:"abc",Status:"pending"}
 result:=JobsStartResponse{}
 switch in.Action{
 case "done":result.Status200=receipt
 case "pending":result.Status202=receipt;result.Header=http.Header{"Location":{"/jobs/abc"}}
 case "empty":result.Status204=true
 case "conflict":result.Status409=&Rejected{Message:"conflict"}
 case "multiple":result.Status200=receipt;result.Status204=true
 case "invalid":result.Status200=&Receipt{}
 case "missing":result.Status202=receipt
 case "extra":result.Status200=receipt;result.Header=http.Header{"Location":{"/jobs/abc"}}
 }
 return result,nil
}
func TestLive(t *testing.T){
 host:=appkit.ModuleFunc("jobs",func(r *appkit.Registry)error{AppKitRegisterHTTP(r)("");return nil})
 app:=appkit.New([]appkit.Module{host}, appkit.DeclareHTTP(appkit.HTTPBinding{Module:"jobs",Service:"web"}), appkit.Security(appkit.SecurityMixed))
 if err:=app.BuildHandlers(t.Context());err!=nil{t.Fatal(err)}
 for _,tc:=range []struct{method,path,pattern string;code int;want string}{
    {"POST","/jobs/done","POST /jobs/{action}",200,"{\"id\":\"abc\",\"status\":\"pending\"}"},
    {"POST","/jobs/pending","POST /jobs/{action}",202,"{\"id\":\"abc\",\"status\":\"pending\"}"},
    {"POST","/jobs/empty","POST /jobs/{action}",204,""},
    {"POST","/jobs/conflict","POST /jobs/{action}",409,"{\"message\":\"conflict\"}"},
    {"GET","/receipt","GET /receipt",200,"{\"data\":{\"id\":\"abc\",\"status\":\"done\"}}"},
    {"GET","/captured","GET /captured",200,"{\"id\":\"abc\",\"status\":\"done\",\"extra\":true}"},
    {"GET","/blank","GET /blank",200,"{\"data\":{}}"},
 }{
  w:=httptest.NewRecorder()
  app.Handler().ServeHTTP(w,httptest.NewRequest(tc.method,tc.path,nil))
  if w.Code!=tc.code || w.Body.String()!=tc.want{t.Errorf("%s: %d %s",tc.path,w.Code,w.Body.String())}
  if tc.code==202 && (w.Header().Get("Location")!="/jobs/abc"||w.Header().Get("Cache-Control")!="no-store"){t.Error(w.Header())}
  if err:=CheckHTTPResponse("Jobs",tc.pattern,w.Result());err!=nil{t.Errorf("%s: %v",tc.path,err)}
 }
 for _,action:=range []string{"multiple","invalid","missing","extra","none"}{
  w:=httptest.NewRecorder()
  app.Handler().ServeHTTP(w,httptest.NewRequest("POST","/jobs/"+action,nil))
  if w.Code!=500 || !strings.Contains(w.Body.String(),"INVALID_OUTPUT") || w.Header().Get("Location")!=""{t.Errorf("%s: %d %s",action,w.Code,w.Body.String())}
 }
}
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", ".")
}

func TestDomainProtocolResponseCheck(t *testing.T) {
	p := &manifest.Project{Kind: "domain", Domain: "jobs", Module: "example.org/domain-jobs", Postgres: true, Embedded: true}
	const src = `syntax="v2"
domain jobs
type View struct { ID string }
service jobs {
    @protocol Reply {
        @public get "/jobs" returns (native View) headers ("Cache-Control": "no-store")
    }
    @protocol Updates {
        @internal post "/stream" returns (sse)
    }
}`
	domain, err := gen.ParseDomain(p, map[string][]byte{"contract/jobs.appkit": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	data, err := render("ping", model{Project: p, Protocols: domain.Protocols})
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/domain-jobs\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", root)))
	write(t, dir, "handler.go", data)
	write(t, dir, "handler_test.go", []byte(`package http
import("net/http/httptest";"testing")
func TestProtocol(t *testing.T){
    w:=httptest.NewRecorder()
    w.Header().Set("Cache-Control","no-store")
    w.Header().Set("Content-Type","application/json")
    w.Write([]byte("{\"id\":\"ok\"}"))
    if err:=CheckHTTPResponse("Reply","GET /jobs",w.Result());err!=nil{t.Fatal(err)}
    if err:=CheckHTTPResponse("Updates","POST /stream",w.Result());err==nil{t.Fatal("accepted JSON stream")}
    w=httptest.NewRecorder()
    w.Header().Set("Content-Type","text/event-stream")
    w.WriteHeader(200)
    if err:=CheckHTTPResponse("Updates","POST /stream",w.Result());err!=nil{t.Fatal(err)}
}
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-mod=readonly", ".")
}
