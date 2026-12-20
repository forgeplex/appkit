package assembly

import (
	"github.com/forgeplex/appkit/internal/manifest"
	"strings"
	"testing"
)

const platformPause = `  - name: DispatchPause
    resource: catalog/v1/pauses
    action: dispatch
    scope: platform
    permission: catalog:manage
    confirmation: pause
    input: {reason: body.reason}
    output: [receipt]
    rules: {reason: {max_length: 200}, receipt: {max_length: 128}}
`

func TestPlatformControlDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(tenantProject))
	if err != nil {
		t.Fatal(err)
	}
	spec := ops + platformPause + typedRoutes
	if _, err = Render(p, []byte(spec)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{
		{"DispatchPause", "CreatePause"}, {"action: dispatch", "action: signal"}, {"confirmation: pause", ""}, {"permission: catalog:manage", "public: true"},
		{"body.reason", "query.reason"}, {"max_length: 200", "max_length: 4097"}, {"max_length: 128", "max_length: 129"},
		{"[receipt]", "[receipt, detail]"}, {"action: dispatch", "action: search"}, {"permission: catalog:manage", "permission: catalog:manage\n    challenge: true"},
	} {
		if _, err := Render(p, []byte(strings.Replace(spec, bad[0], bad[1], 1))); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, extra := range []string{"inbox: catalog.item.pause.v1", "snapshot: {version: string}", "guarded: true", "invalidateLocal: true", "tenantFrom: {field: reason, permission: catalog:delegate}"} {
		if _, err := Render(p, []byte(strings.Replace(spec, "action: dispatch", "action: dispatch\n    "+extra, 1))); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
}

func TestPlatformControlDispatch(t *testing.T) {
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files[declaration] = tenantProject
	files[APIFile] = strings.Replace(strings.Replace(tenantAPI(), "invalidateLocal: true", "", 1), "operations:\n", "operations:\n"+platformPause, 1)
	files["internal/catalog/usecase_dispatchpause.go"] = `package catalog
 import ("context";"github.com/forgeplex/appkit/apperr")
 var Pauses int
 func(s *Service)AuthorizeDispatchPause(_ context.Context,in DispatchPauseInput)error{
  if in.Reason=="denied"{return apperr.PermissionDenied("target")}
  return nil
 }
 func(s *Service)dispatchPause(_ context.Context,in DispatchPauseInput)(DispatchPauseOutput,error){
 Pauses++
 return DispatchPauseOutput{Receipt:"paused:"+in.Reason},nil
 }`
	files["internal/catalog/usecase_dispatchpause_test.go"] = `package catalog
 import ("context";"testing")
 // Go identifiers are case-sensitive. Require both method signatures on
 // the same concrete service, then verify dispatch through HTTP below.
 var _ interface{
   DispatchPause(context.Context, DispatchPauseInput)(DispatchPauseOutput,error)
   dispatchPause(context.Context, DispatchPauseInput)(DispatchPauseOutput,error)
 }=(*Service)(nil)
 func TestDispatchPause(t *testing.T){if ValidateDispatchPauseInput(DispatchPauseInput{})==nil{t.Fatal("missing reason")}}`
	files["internal/http/dispatch_test.go"] = `package http_test
 import(
 "context";"net/http/httptest";"strings";"testing";"log/slog"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest";"github.com/forgeplex/appkit/apperr";"github.com/forgeplex/appkit/callctx"
 "example.org/catalog/internal/catalog";api "example.org/catalog/internal/http"
 )
 func TestPlatformControl(t *testing.T){
 // No writer or database connection is bound.
 svc:=&catalog.Service{}
 actor:=appkit.Actor{UserID:"admin",Perms:[]string{"catalog:manage"}}
 ctx:=appkit.WithActor(t.Context(),actor)
 if _,err:=svc.DispatchPause(ctx,catalog.DispatchPauseInput{Reason:"risk"});err==nil{t.Fatal("direct dispatch")}
 const body="{\"reason\":\"risk\"}"
 calls:=0
 confirm:=apptest.UserConfirmation(t,"catalog.DispatchPause","platform",func(c context.Context,req appkit.ConfirmationRequest)error{
 calls++
 if calls!=1||req.ID!="proof"||string(req.Body)!=body||req.Operation!="catalog.DispatchPause"{return apperr.PermissionDenied("unapproved")}
 return nil
 })
 h:=api.NewDispatchPauseHandler(slog.Default(),svc,confirm)
 send:=func(c context.Context,raw,id,key string)int{
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/pauses/dispatch",strings.NewReader(raw))
 r.Header.Set("Content-Type","application/json")
 if id!=""{r.Header.Set("X-Action-Auth-ID",id)}
 if key!=""{r.Header.Set("Idempotency-Key",key)}
 w:=httptest.NewRecorder();h.ServeHTTP(w,r)
 if w.Code==200 && (!strings.Contains(w.Body.String(),"\"receipt\":\"paused:risk\"")||w.Header().Get("Cache-Control")!="no-store"){t.Fatal(w.Body.String())}
 return w.Code
 }
 if send(ctx,"{\"reason\":\"denied\"}","proof","")!=403 || send(ctx,body,"","")!=403||send(ctx,"{}","proof","")<400||send(ctx,body,"proof","a")<400||
 send(callctx.With(ctx,callctx.Meta{TenantID:"another"}),body,"proof","")!=403||
 send(appkit.WithActor(ctx,appkit.Actor{UserID:"admin"}),body,"proof","")!=403||calls!=0||catalog.Pauses!=0{t.Fatal("invalid admission",calls,catalog.Pauses)}
 if send(ctx,body,"proof","")!=200||send(ctx,body,"proof","")!=403||calls!=2||catalog.Pauses!=1{t.Fatal("wrong dispatch count",calls,catalog.Pauses)}
 }`
	dir := t.TempDir()
	for name, data := range files {
		write(t, dir, name, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "-count=1", "./internal/catalog", "./internal/http", "./internal/module")
}
