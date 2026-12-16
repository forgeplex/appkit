package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const invokePreview = `  - name: InvokePreview
    action: invoke
    resource: catalog/v1/previews
    permission: catalog:invoke
    invokeMiB: 2
`

func TestInvocation(t *testing.T) {
	files := map[string]string{}
	rename := strings.NewReplacer("contract/items", "contract/catalogv2", "package items", "package catalogv2", "ProvideItems", "ProvideCatalogv2", "items.", "catalogv2.")
	for path, data := range typedFixture(t) {
		files[rename.Replace(path)] = rename.Replace(data)
	}
	files[declaration] += "tenant: true\n"
	delete(files, "catalog_test.go")
	files["contract/catalogv2/contract.go"] += `
 type PreviewRequestV2 struct{Text string}
 type PreviewResponseV2 struct{Size int}
 `
	files["internal/catalog/usecase_invokepreview.go"] = `package catalog
 import "context"
 func(s *Service)invokePreview(_ context.Context,in InvokePreviewInput)(InvokePreviewOutput,error){
   return InvokePreviewOutput{Size:len(in.Text)},nil
 }`
	files["internal/http/invocation_test.go"] = `package http
 import(
 "testing";"strings";"net/http/httptest"
 "github.com/forgeplex/appkit";"github.com/forgeplex/appkit/callctx";"github.com/forgeplex/appkit/tx"
 "example.org/catalog/internal/catalog"
 )
 func TestScope(t *testing.T){
  svc:=new(catalog.Service)
  h:=NewInvokePreviewHandler(nil,svc)
  ctx:=callctx.With(t.Context(),callctx.Meta{TenantID:"alpha"})
  caller:=appkit.Actor{TenantID:"alpha",UserID:"uid",Perms:[]string{"catalog:invoke"}}
  good:=appkit.WithActor(ctx,caller)
  if _,err:=svc.InvokePreview(ctx,catalog.InvokePreviewInput{});err==nil{t.Fatal("missing actor")}
  if _,err:=svc.InvokePreview(tx.WithReadAllTenants(good),catalog.InvokePreviewInput{});err==nil{t.Fatal("all tenants")}
  if _,err:=svc.InvokePreview(tx.With(good,struct{}{}),catalog.InvokePreviewInput{});err==nil{t.Fatal("inherited transaction")}
  caller.TenantID="beta"
  if _,err:=svc.InvokePreview(appkit.WithActor(ctx,caller),catalog.InvokePreviewInput{});err==nil{t.Fatal("mismatched tenant")}
  caller.TenantID="alpha";caller.Perms=nil
  if _,err:=svc.InvokePreview(appkit.WithActor(ctx,caller),catalog.InvokePreviewInput{});err==nil{t.Fatal("missing permission")}
  req:=httptest.NewRequestWithContext(good,"POST","/catalog/v1/previews/invoke",strings.NewReader("{\"Text\":\"hello\"}"))
  req.Header.Set("Content-Type","application/json")
  w:=httptest.NewRecorder()
  h.ServeHTTP(w,req)
  if w.Code!=200||w.Body.String()!="{\"data\":{\"Size\":5}}"{t.Fatal(w.Code,w.Body.String())}
 }`
	files[APIFile] = ops + readOp + writeOp + invokePreview + typedRoutes
	dir := t.TempDir()
	for path, data := range files {
		write(t, dir, path, []byte(data))
	}
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "test", "-mod=mod", "./...")
	p, err := manifest.ParseV2([]byte(files[declaration]))
	if err != nil {
		t.Fatal(err)
	}
	counts, _, _, err := InspectDeclarations(dir, p)
	if err != nil || counts.Invocations != 1 || counts.Reads != 1 || counts.Writes != 1 {
		t.Fatal(counts, err)
	}
	for _, bad := range []string{"    public: true", "    challenge: true", "    scope: platform", "    input: {}", "    output: [url]", "    inbox: catalog.preview", "    snapshot: {id: string}", "    tenantFrom: {field: id, permission: catalog:delegate}"} {
		if _, err := Render(p, []byte(ops+invokePreview+bad+"\n"+typedRoutes)); err == nil {
			t.Fatal(bad)
		}
	}
	for _, change := range [][2]string{{"InvokePreview", "Preview"}, {"catalog:invoke", "catalog:read"}, {"MiB: 2", "MiB: 65"}, {"MiB: 2", "MiB: 0"}, {"action: invoke", "action: create"}} {
		if _, err := Render(p, []byte(ops+strings.ReplaceAll(invokePreview, change[0], change[1])+typedRoutes)); err == nil {
			t.Fatal(change)
		}
	}
	if _, err := Render(p, []byte(ops+invokePreview+typedRoutes)); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(p, []byte(ops+readOp+"    invokeMiB: 1\n"+typedRoutes)); err == nil {
		t.Fatal("invokeMiB on read")
	}
	p.Packages = nil
	if _, err := Render(p, []byte(ops+invokePreview+typedRoutes)); err == nil {
		t.Fatal("missing v2 contract")
	}
}
