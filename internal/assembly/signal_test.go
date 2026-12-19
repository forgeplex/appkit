package assembly

import (
	"github.com/forgeplex/appkit/internal/manifest"
	"strings"
	"testing"
)

const pauseSignal = `  - name: SignalPause
    resource: catalog/v1/pauses
    action: signal
    scope: platform
    permission: catalog:manage
    confirmation: pause
    input: {reason: body.reason}
    output: [receipt]
    rules: {reason: {max_length: 200}, receipt: {max_length: 128}}
`

func TestSignalDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(tenantProject))
	if err != nil {
		t.Fatal(err)
	}
	spec := ops + pauseSignal + typedRoutes
	if _, err = Render(p, []byte(spec)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{
		{"SignalPause", "CreatePause"}, {"scope: platform", ""}, {"confirmation: pause", ""}, {"permission: catalog:manage", "public: true"},
		{"body.reason", "query.reason"}, {"max_length: 200", "max_length: 4097"}, {"max_length: 128", "max_length: 129"},
		{"[receipt]", "[receipt, detail]"}, {"action: signal", "action: search"}, {"permission: catalog:manage", "permission: catalog:manage\n    challenge: true"},
	} {
		if _, err := Render(p, []byte(strings.Replace(spec, bad[0], bad[1], 1))); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, extra := range []string{"inbox: catalog.item.pause.v1", "snapshot: {version: string}", "guarded: true", "invalidateLocal: true", "tenantFrom: {field: reason, permission: catalog:delegate}"} {
		if _, err := Render(p, []byte(strings.Replace(spec, "action: signal", "action: signal\n    "+extra, 1))); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
}

func TestSignalDispatch(t *testing.T) {
	files := typedFixture(t)
	delete(files, "catalog_test.go")
	files[declaration] = tenantProject
	files[APIFile] = strings.Replace(strings.Replace(tenantAPI(), "invalidateLocal: true", "", 1), "operations:\n", "operations:\n"+pauseSignal, 1)
	files["internal/catalog/usecase_signalpause.go"] = `package catalog
 import "context"
 var Pauses int
 func(s *Service)signalPause(_ context.Context,in SignalPauseInput)(SignalPauseOutput,error){
 Pauses++
 return SignalPauseOutput{Receipt:"paused:"+in.Reason},nil
 }`
	files["internal/catalog/usecase_signalpause_test.go"] = `package catalog
 import ("context";"testing")
 // Go identifiers are case-sensitive. Require both method signatures on
 // the same concrete service, then verify dispatch through HTTP below.
 var _ interface{
   SignalPause(context.Context, SignalPauseInput)(SignalPauseOutput,error)
   signalPause(context.Context, SignalPauseInput)(SignalPauseOutput,error)
 }=(*Service)(nil)
 func TestSignalPause(t *testing.T){if ValidateSignalPauseInput(SignalPauseInput{})==nil{t.Fatal("missing reason")}}`
	files["internal/http/signal_test.go"] = `package http_test
 import(
 "context";"net/http/httptest";"strings";"testing";"log/slog"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest";"github.com/forgeplex/appkit/apperr";"github.com/forgeplex/appkit/callctx"
 "example.org/catalog/internal/catalog";api "example.org/catalog/internal/http"
 )
 func TestSignal(t *testing.T){
 // No writer or database connection is bound.
 svc:=&catalog.Service{}
 actor:=appkit.Actor{UserID:"admin",Perms:[]string{"catalog:manage"}}
 ctx:=appkit.WithActor(t.Context(),actor)
 if _,err:=svc.SignalPause(ctx,catalog.SignalPauseInput{Reason:"risk"});err==nil{t.Fatal("direct dispatch")}
 const body="{\"reason\":\"risk\"}"
 calls:=0
 confirm:=apptest.UserConfirmation(t,"catalog.SignalPause","platform",func(c context.Context,req appkit.ConfirmationRequest)error{
 calls++
 if calls!=1||req.ID!="proof"||string(req.Body)!=body||req.Operation!="catalog.SignalPause"{return apperr.PermissionDenied("unapproved")}
 return nil
 })
 h:=api.NewSignalPauseHandler(slog.Default(),svc,confirm)
 send:=func(c context.Context,raw,id,key string)int{
 r:=httptest.NewRequestWithContext(c,"POST","/catalog/v1/pauses/signal",strings.NewReader(raw))
 r.Header.Set("Content-Type","application/json")
 if id!=""{r.Header.Set("X-Action-Auth-ID",id)}
 if key!=""{r.Header.Set("Idempotency-Key",key)}
 w:=httptest.NewRecorder();h.ServeHTTP(w,r)
 if w.Code==200 && (!strings.Contains(w.Body.String(),"\"receipt\":\"paused:risk\"")||w.Header().Get("Cache-Control")!="no-store"){t.Fatal(w.Body.String())}
 return w.Code
 }
 if send(ctx,body,"","")!=403||send(ctx,"{}","proof","")<400||send(ctx,body,"proof","a")<400||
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
