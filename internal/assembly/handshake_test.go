package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const handshakeSpec = `  - name: HandshakeStart
    resource: catalog/v1/starts
    action: handshake
    permission: catalog:manage
    input: {purpose: body.purpose}
    output: [challenge_id, challenge]
    rules: {purpose: {max_length: 32}, challenge_id: {max_length: 128}, challenge: {max_length: 128}}
  - name: HandshakeFinish
    resource: catalog/v1/finishes
    action: handshake
    permission: catalog:manage
    input: {challenge_id: body.challenge_id, proof: body.proof}
    output: [confirmation_id]
    rules: {challenge_id: {max_length: 128}, proof: {max_length: 512, sensitive: true}, confirmation_id: {max_length: 128}}
`

func TestHandshakeDeclaration(t *testing.T) {
	p, e := manifest.ParseV2([]byte(tenantProject))
	if e != nil {
		t.Fatal(e)
	}
	spec := ops + handshakeSpec + typedRoutes
	files, e := Render(p, []byte(spec))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Count(string(files["api/http.gen.md"]), "no business command, replay or automatic retry.\n") != 2 {
		t.Fatal("handshake documentation must end on its own line")
	}
	dir := t.TempDir()
	for key, value := range typedFixture(t) {
		write(t, dir, key, []byte(value))
	}
	write(t, dir, declaration, []byte(tenantProject))
	write(t, dir, APIFile, []byte(spec))
	counts, _, _, err := InspectDeclarations(dir, p)
	if err != nil || counts.Reads != 0 || counts.Writes != 0 || counts.Invocations != 2 {
		t.Fatal("authentication challenges are not reads", counts, err)
	}
	for _, bad := range [][2]string{
		{"HandshakeStart", "CreateStart"}, {"action: handshake", "action: action.handshake"}, {"permission: catalog:manage", "public: true"},
		{"body.purpose", "query.purpose"}, {"body.proof", "body.alias"}, {"sensitive: true", "sensitive: false"}, {"sensitive: true", "sensitive: true, optional: true"}, {"[challenge_id, challenge]", "[challenge_id]"},
		{"challenge_id: body.challenge_id", "challenge_id: query.challenge_id"}, {"action: handshake", "action: handshake\n    confirmation: previous"},
	} {
		if _, e = Render(p, []byte(ops+strings.Replace(handshakeSpec, bad[0], bad[1], 1)+typedRoutes)); e == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestHandshakeSession(t *testing.T) {
	for _, scope := range []string{"tenant", "platform"} {
		t.Run(scope, func(t *testing.T) {
			files := typedFixture(t)
			delete(files, "catalog_test.go")
			files[declaration] = tenantProject
			spec := handshakeSpec
			if scope == "platform" {
				spec, _, _ = strings.Cut(spec, "  - name: HandshakeFinish")
			}
			tenant := "one"
			if scope == "platform" {
				spec = strings.ReplaceAll(spec, "action: handshake", "action: handshake\n    scope: platform")
				tenant = ""
			}
			files[APIFile] = strings.Replace(strings.Replace(tenantAPI(), "invalidateLocal: true", "", 1), "operations:\n", "operations:\n"+spec, 1)
			files["internal/catalog/usecase_handshakestart.go"] = `package catalog
 import "context"
 var Started int
 func(s *Service)handshakeStart(ctx context.Context,in HandshakeStartInput)(HandshakeStartOutput,error){Started++;return HandshakeStartOutput{ChallengeID:"ref",Challenge:"challenge"},nil}
 `
			files["internal/catalog/usecase_handshakestart_test.go"] = `package catalog
 import "testing"
 func TestHandshakeStart(t *testing.T){if ValidateHandshakeStartInput(HandshakeStartInput{})==nil{t.Fatal("purpose missing")}}`
			if scope == "tenant" {
				files["internal/catalog/usecase_handshakefinish.go"] = `package catalog
 import "context"
 func(s *Service)handshakeFinish(ctx context.Context,in HandshakeFinishInput)(HandshakeFinishOutput,error){return HandshakeFinishOutput{ConfirmationID:"receipt"},nil}
 `
				files["internal/catalog/usecase_handshakefinish_test.go"] = `package catalog
 import "testing"
 func TestHandshakeFinish(t *testing.T){if ValidateHandshakeFinishInput(HandshakeFinishInput{})==nil{t.Fatal("proof missing")}}`
			}
			files["internal/http/handshake_test.go"] = strings.ReplaceAll(`package http_test
 import(
 "fmt";contractapi "example.org/catalog/contract/api"
 "context";"net/http";"net/http/httptest";"strings";"testing";"log/slog"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apperr";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx"
 "example.org/catalog/internal/catalog";api "example.org/catalog/internal/http"
 )
 func TestReplyLogging(t *testing.T){
 reply:=contractapi.HandshakeStartReply{Challenge:"secret"}
 if fmt.Sprint(reply)!="[REDACTED]" || fmt.Sprintf("%#v",reply)!="[REDACTED]" || slog.AnyValue(reply).Resolve().String()!="[REDACTED]"{t.Fatal("unredacted challenge")}
 }
 func TestLiveSession(t *testing.T){
 svc:=new(catalog.Service)
 a:=appkit.Actor{UserID:"user",TenantID:"TENANT",Perms:[]string{"catalog:manage"}}
 ctx:=appkit.WithActor(callctx.With(t.Context(),callctx.Meta{TenantID:a.TenantID}),a)
 if _,e:=svc.HandshakeStart(ctx,catalog.HandshakeStartInput{Purpose:"test"});e==nil{t.Fatal("direct invocation")}
 allow:=false
 const target="/catalog/v1/starts/handshake"
 m:=appkit.ModuleFunc("catalog",func(r *appkit.Registry)error{
 r.Permissions(appkit.PermissionDecl{Code:"catalog:manage",Name:"Manage",Category:"catalog"})
 r.MountHandshake("HandshakeStart","POST "+target,"catalog:manage",api.NewHandshakeStartHandler(slog.Default(),svc))
 return nil
 })
 sessions:=appkit.ModuleFunc("sessions",func(r *appkit.Registry)error{
 r.UserSessionPolicy("live",func(context.Context,appkit.UserSessionRequest)error{if !allow{return apperr.PermissionDenied("expired")};return nil})
 return nil
 })
 type testIdentity struct{}
 login:=appkit.Middleware(func(next http.Handler)http.Handler{return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
 c,ok:=r.Context().Value(testIdentity{}).(context.Context)
 if !ok{t.Fatal("missing fixture identity")}
 next.ServeHTTP(w,r.WithContext(c))
 })})
 build:=func(b appkit.OperationBinding)(*appkit.App,error){
 server:=appkit.New([]appkit.Module{sessions,m},appkit.Security(appkit.SecurityMixed),login,appkit.ExposeOperations(b))
 return server,server.BuildHandlers(t.Context())}
 b:=appkit.OperationBinding{Operation:"catalog.HandshakeStart",Audience:"user"}
 if _,e:=build(b);e==nil{t.Fatal("no session policy")}
 b.Provider,b.Policy="sessions","live"
 server,e:=build(b);if e!=nil{t.Fatal(e)}
 send:=func(c context.Context,q,k,body string)int{
 r:=httptest.NewRequestWithContext(context.WithValue(t.Context(),testIdentity{},c),"POST",target+q,strings.NewReader(body))
 r.Header.Set("Content-Type","application/json")
 if k!=""{r.Header.Set(k,"v")}
 w:=httptest.NewRecorder();server.Handler().ServeHTTP(w,r)
 if w.Code==http.StatusOK&&(!strings.Contains(w.Body.String(),"\"challenge_id\":\"ref\"")||w.Header().Get("Cache-Control")!="no-store"){t.Fatal(w.Body.String())}
 return w.Code
 }
 const body="{\"purpose\":\"sign\"}"
 if code:=send(ctx,"","","{");code!=403{t.Fatal("session before input",code)}
 allow=true
 if send(ctx,"?","",body)<400||send(ctx,"","Idempotency-Key",body)<400||send(ctx,"","X-Action-Auth-ID",body)<400||send(ctx,"","","{}")<400||catalog.Started!=0{t.Fatal("bad envelope")}
 for _,bad:=range []context.Context{tx.With(ctx,struct{}{}),tx.WithReadAllTenants(ctx),appkit.WithAuthPrincipal(ctx,appkit.AuthPrincipal{Scheme:"api",SubjectID:"other"}),appkit.WithServicePrincipal(ctx,appkit.ServicePrincipal{Subject:"worker"}),callctx.With(ctx,callctx.Meta{TenantID:"wrong"})}{
 if send(bad,"","",body)<400{t.Fatal("scope")}
 }
 if code:=send(ctx,"","",body);code!=200||catalog.Started!=1{t.Fatal(code,catalog.Started)}
 }`, "TENANT", tenant)
			dir := t.TempDir()
			for key, value := range files {
				write(t, dir, key, []byte(value))
			}
			if err := Generate(t.Context(), dir, false); err != nil {
				t.Fatal(err)
			}
			if err := Generate(t.Context(), dir, true); err != nil {
				t.Fatal(err)
			}
			run(t, dir, "test", "-mod=mod", "-count=1", "./internal/catalog", "./internal/http", "./internal/module")
		})
	}
}
