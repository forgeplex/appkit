package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

const invokePreview = `  - name: InvokePreview
    action: invoke
    resource: catalog/v1/previews
    permission: catalog:invoke
`

func TestInvocation(t *testing.T) {
	files := map[string]string{}
	rename := strings.NewReplacer("contract/items", "contract/catalogv2", "package items", "package catalogv2", "ProvideItems", "ProvideCatalogv2", "items.", "catalogv2.")
	for path, data := range typedFixture(t) {
		files[rename.Replace(path)] = rename.Replace(data)
	}
	files[declaration] += "tenant: true\n"
	delete(files, "catalog_test.go")
	delete(files, "contract/catalogv2/contract.go")
	const capability = "contract/catalogv2/contract.yaml"
	files[capability] = `version: 2
package: catalogv2
system: catalog
types:
  - {name: PreviewRequest, fields: [{name: text, type: string}]}
  - {name: PreviewResponse, fields: [{name: size, type: int}]}
methods:
  - {name: Preview, kind: unary, path: /v2/preview, internalRPC: service, invokeMiB: 2, doc: Preview}
`
	const ports = "internal/module/ports.go"
	files[ports] = strings.NewReplacer(`func(adapter)Get()string{return "ok"}`, `func(adapter)Preview(_ context.Context,in catalogv2.PreviewRequestV2)(catalogv2.PreviewResponseV2,error){return catalogv2.PreviewResponseV2{Size:len(in.Text)},nil}`, `w.Write([]byte(s.Get()))`, `_=s`).Replace(files[ports])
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
  req:=httptest.NewRequestWithContext(good,"POST","/catalog/v1/previews/invoke",strings.NewReader("{\"text\":\"hello\"}"))
  req.Header.Set("Content-Type","application/json")
  w:=httptest.NewRecorder()
  h.ServeHTTP(w,req)
  if w.Code!=200||w.Body.String()!="{\"data\":{\"size\":5}}"{t.Fatal(w.Code,w.Body.String())}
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
	// Inspection must resolve the same V2 invoke limit from the published package.
	inventory, err := InspectMigration(t.Context(), dir, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if r := inventoryEntry(t, inventory.Baseline, "catalogd", "InvokePreview", "unmounted"); r.InvokeMiB != 2 || r.Envelope != "typed" {
		t.Fatal(r)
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
	for _, bad := range []string{"    invokeMiB: 2", "    public: true", "    challenge: true", "    scope: platform", "    input: {}", "    output: [url]", "    inbox: catalog.preview", "    snapshot: {id: string}", "    tenantFrom: {field: id, permission: catalog:delegate}"} {
		if _, _, _, err := gen.ParseOperations(p, []byte(ops+invokePreview+bad+"\n"+typedRoutes)); err == nil {
			t.Fatal(bad)
		}
	}
	for _, change := range [][2]string{{"InvokePreview", "Preview"}, {"catalog:invoke", "catalog:read"}, {"action: invoke", "action: create"}} {
		if _, _, _, err := gen.ParseOperations(p, []byte(ops+strings.ReplaceAll(invokePreview, change[0], change[1])+typedRoutes)); err == nil {
			t.Fatal(change)
		}
	}
	if _, err := Render(p, []byte(ops+invokePreview+typedRoutes)); err == nil || !strings.Contains(err.Error(), "invokeMiB") {
		t.Fatal("missing capability accepted", err)
	}
	write(t, dir, APIFile, []byte(strings.Replace(files[APIFile], "InvokePreview", "InvokeUnknown", 1)))
	if _, err := Plan(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "InvokeUnknown") {
		t.Fatal("unpublished capability", err)
	}
	write(t, dir, APIFile, []byte(files[APIFile]))
	write(t, dir, capability, []byte(strings.Replace(files[capability], "invokeMiB: 2", "invokeMiB: 3", 1)))
	r, err := Inspect(dir, p)
	if err != nil || !strings.Contains(string(r.Files["api/http.gen.md"]), "up to 3 MiB") {
		t.Fatal("missing derived request limit", err)
	}
	if !strings.Contains(string(r.Files["internal/http/op_invokepreview.gen.go"]), "Invocation(log, 3,") {
		t.Fatal("HTTP did not inherit new cap")
	}
	if _, err := Render(p, []byte(ops+readOp+"    invokeMiB: 1\n"+typedRoutes)); err == nil {
		t.Fatal("invokeMiB on read")
	}
	p.Packages = nil
	if _, err := Render(p, []byte(ops+invokePreview+typedRoutes)); err == nil {
		t.Fatal("missing v2 contract")
	}
}
