package assembly

import (
	"github.com/forgeplex/appkit/internal/manifest"
	"strings"
	"testing"
)

const recallDispatch = `  - name: DispatchRecall
    resource: catalog/v1/recalls
    action: dispatch
    permission: catalog:manage
    confirmation: recall
    input: {shipment: body.shipment, note: body.note}
    output: [receipt]
    rules: {shipment: {max_length: 32}, note: {optional: true, max_length: 128}, receipt: {max_length: 128}}
`

func sensitiveRecall(spec string) string {
	spec = strings.Replace(spec, "input: {shipment:", "input: {command_id: body.command_id, shipment:", 1)
	spec = strings.Replace(spec, "rules: {shipment:", "rules: {command_id: {format: uuid}, shipment:", 1)
	return strings.Replace(spec, "receipt: {max_length: 128}", "receipt: {sensitive: true, max_length: 128}", 1)
}

func TestDispatchDeclaration(t *testing.T) {
	p, err := manifest.ParseV2([]byte(tenantProject))
	if err != nil {
		t.Fatal(err)
	}
	spec := ops + recallDispatch + typedRoutes
	if _, err = Render(p, []byte(spec)); err != nil {
		t.Fatal(err)
	}
	secret := sensitiveRecall(recallDispatch)
	for _, bad := range [][2]string{
		{"command_id: body.command_id, ", ""}, {"format: uuid", "format: integer"}, {"format: uuid", "format: uuid, optional: true"},
		{"sensitive: true, max_length: 128", "sensitive: true"}, {"confirmation: recall", ""}, {"shipment: body.shipment", "receipt: body.receipt, shipment: body.shipment"},
	} {
		if _, err := Render(p, []byte(ops+strings.Replace(secret, bad[0], bad[1], 1)+typedRoutes)); err == nil {
			t.Errorf("accepted sensitive receipt %v", bad)
		}
	}
	for _, bad := range [][2]string{
		{"DispatchRecall", "CreateRecall"}, {"confirmation: recall", ""}, {"permission: catalog:manage", "public: true"},
		{"body.shipment", "query.shipment"}, {"body.shipment", "body.someone"}, {"action: dispatch", "action: action.dispatch"},
		{"permission: catalog:manage", "permission: catalog:manage\n    challenge: true"},
	} {
		if _, err := Render(p, []byte(strings.Replace(spec, bad[0], bad[1], 1))); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, extra := range []string{"inbox: catalog.recall.v1", "snapshot: {version: string}", "guarded: true", "invalidateLocal: true", "tenantFrom: {field: shipment, permission: catalog:delegate}"} {
		if _, err := Render(p, []byte(strings.Replace(spec, "action: dispatch", "action: dispatch\n    "+extra, 1))); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
}

func TestDispatchUserScopes(t *testing.T) {
	for _, name := range []string{"tenant-user", "platform", "tenant-user-sensitive", "platform-sensitive"} {
		t.Run(name, func(t *testing.T) {
			scope, secret := strings.CutSuffix(name, "-sensitive")
			files := typedFixture(t)
			delete(files, "catalog_test.go")
			files[declaration] = tenantProject
			spec := recallDispatch
			if secret {
				spec = sensitiveRecall(spec)
			}
			if scope == "platform" {
				spec = strings.Replace(spec, "action: dispatch", "action: dispatch\n    scope: platform", 1)
			}
			files[APIFile] = strings.Replace(strings.Replace(tenantAPI(), "invalidateLocal: true", "", 1), "operations:\n", "operations:\n"+spec, 1)
			files["internal/catalog/usecase_dispatchrecall.go"] = `package catalog
 import ("context";"github.com/forgeplex/appkit/apperr")
 var Checks,Attempts int
 func(s *Service)AuthorizeDispatchRecall(ctx context.Context,in DispatchRecallInput)error{
 Checks++
 if in.Shipment=="other"{return apperr.PermissionDenied("foreign shipment")}
 if in.Note!=nil{*in.Note="mutated"}
 return nil
 }
 func(s *Service)dispatchRecall(ctx context.Context,in DispatchRecallInput)(DispatchRecallOutput,error){
 Attempts++
 if in.Shipment=="lost"{return DispatchRecallOutput{},apperr.Unavailable(nil)}
 return DispatchRecallOutput{Receipt:*in.Note},nil
 }`
			files["internal/catalog/usecase_dispatchrecall_test.go"] = `package catalog
 import "testing"
 func TestDispatchRecall(t *testing.T){if ValidateDispatchRecallInput(DispatchRecallInput{})==nil{t.Fatal("missing shipment")}}`
			files["internal/http/dispatch_test.go"] = strings.ReplaceAll(`package http_test
 import(
 "context";"net/http/httptest";"strings";"testing";"log/slog"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/apptest";"github.com/forgeplex/appkit/apperr";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx"
 "example.org/catalog/internal/catalog";api "example.org/catalog/internal/http"
 )
 func TestDispatch(t *testing.T){
 const scope="SCOPE"
 tenant,other:="one",""
 if scope=="platform"{tenant,other=other,tenant}
 svc:=&catalog.Service{}
 actor:=appkit.Actor{UserID:"admin",TenantID:tenant,Perms:[]string{"catalog:manage"}}
 ctx:=appkit.WithActor(callctx.With(t.Context(),callctx.Meta{TenantID:tenant}),actor)
 if _,err:=svc.DispatchRecall(ctx,catalog.DispatchRecallInput{Shipment:"a"});err==nil{t.Fatal("direct dispatch")}
 const body="{\"shipment\":\"a\",\"note\":\"original\"}"
 const path="/catalog/v1/recalls/dispatch"
 calls:=0
 used:=map[string]bool{}
 confirm:=apptest.UserConfirmation(t,"catalog.DispatchRecall",scope,func(c context.Context,req appkit.ConfirmationRequest)error{
 calls++
 if req.Operation!="catalog.DispatchRecall"||req.Method!="POST"||req.RequestURI!=path||used[req.ID]||
 !(req.ID=="proof"&&string(req.Body)==body||req.ID=="uncertain"&&string(req.Body)==strings.Replace(body,"\"a\"","\"lost\"",1)){return apperr.PermissionDenied("unapproved")}
 used[req.ID]=true
 return nil
 })
 h:=api.NewDispatchRecallHandler(slog.Default(),svc,confirm)
 send:=func(c context.Context,raw,id,key,query string)int{
 r:=httptest.NewRequestWithContext(c,"POST",path+query,strings.NewReader(raw))
 r.Header.Set("Content-Type","application/json")
 if id!=""{r.Header.Set("X-Action-Auth-ID",id)}
 if key!=""{r.Header.Set("Idempotency-Key",key)}
 w:=httptest.NewRecorder();h.ServeHTTP(w,r)
 if w.Code==200 && (!strings.Contains(w.Body.String(),"\"receipt\":\"original\"")||w.Header().Get("Cache-Control")!="no-store"){t.Fatal(w.Body.String())}
 return w.Code
 }
 canceled,cancel:=context.WithCancel(ctx);cancel()
 changed:=actor;changed.TenantID=other
 for i,bad:=range []context.Context{canceled,tx.With(ctx,struct{}{}),tx.WithReadAllTenants(ctx),callctx.With(ctx,callctx.Meta{TenantID:"wrong"}),appkit.WithActor(callctx.With(ctx,callctx.Meta{TenantID:other}),changed),appkit.WithActor(ctx,appkit.Actor{UserID:"admin",TenantID:tenant}),appkit.WithAuthPrincipal(ctx,appkit.AuthPrincipal{Scheme:"partner",SubjectID:"api"}),appkit.WithServicePrincipal(ctx,appkit.ServicePrincipal{Subject:"worker"})}{
 if send(bad,body,"proof","","")<400{t.Fatal("accepted invalid scope",i)}
 }
 if send(ctx,"{}","proof","","")<400||send(ctx,body,"proof","replay","")<400||send(ctx,body,"proof","","?")<400||catalog.Checks!=0{t.Fatal("invalid scope reached object lookup",catalog.Checks)}
 if send(ctx,body,"","","")!=403||send(ctx,strings.Replace(body,"\"a\"","\"other\"",1),"proof","","")!=403||calls!=0||catalog.Attempts!=0{t.Fatal("unauthorized dispatch",calls)}
 if send(ctx,strings.Replace(body,"original","altered",1),"proof","","")!=403||send(ctx,body,"proof","","")!=200||send(ctx,body,"proof","","")!=403||catalog.Attempts!=1{t.Fatal("duplicate or mutated request",catalog.Attempts)}
 lost:=strings.Replace(body,"\"a\"","\"lost\"",1)
 if send(ctx,lost,"uncertain","","")<500||send(ctx,lost,"uncertain","","")!=403||catalog.Attempts!=2{t.Fatal("uncertain result retried",catalog.Attempts)}
 }`, "SCOPE", scope)
			if secret {
				const path = "internal/http/dispatch_test.go"
				s := strings.Replace(files[path], `{\"shipment\":`, `{\"command_id\":\"84892f72-16b3-4fee-9610-c4a3b54ced7c\",\"shipment\":`, 1)
				s = strings.Replace(s, `"context";`, `"fmt";contractapi "example.org/catalog/contract/api";"context";`, 1)
				files[path] = s + `
 func TestReceiptLogging(t *testing.T){
 for _,v:=range []any{catalog.DispatchRecallOutput{Receipt:"private"},contractapi.DispatchRecallReply{Receipt:"private"}}{
 if fmt.Sprint(v)!="[REDACTED]"||fmt.Sprintf("%#v",v)!="[REDACTED]"||slog.AnyValue(v).Resolve().String()!="[REDACTED]"{t.Fatal("sensitive receipt visible")}
 }
 }`
			}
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
