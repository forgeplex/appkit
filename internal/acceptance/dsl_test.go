package acceptance

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	files "github.com/forgeplex/appkit/internal/workspace"
)

func TestContractDSL(t *testing.T) {
	w := newWorkspace(t)
	domain := w.newProject(t, "merchant", false, true, true)
	if err := assembly.Generate(t.Context(), domain, true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(domain, "contract/merchant.appkit")
	data := read(t, "../gen/testdata/roles/contract/merchant.appkit")
	write(t, path, data)
	for _, name := range []string{"GetMerchantProfile", "GetMerchantDetail", "UpdateMerchantFee"} {
		plan, err := assembly.PlanAdd(t.Context(), domain, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := files.Apply(t.Context(), domain, plan); err != nil {
			t.Fatal(err)
		}
	}
	if err := assembly.Generate(t.Context(), domain, true); err != nil {
		t.Fatal(err)
	}
	w.goOK(t, domain, nil, "mod", "tidy")
	w.goOK(t, domain, nil, "build", "-mod=readonly", "./...")
	catalog := read(t, filepath.Join(domain, "contract/catalog/catalog.gen.go"))
	for _, v := range []string{"PermProfileRead", "merchant:detail_read", "merchant:fee_update", "读取商户基础资料"} {
		if !bytes.Contains(catalog, []byte(v)) {
			t.Fatalf("missing %s in catalog %s", v, catalog)
		}
	}
	plan, err := assembly.Plan(t.Context(), domain)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, append(data, []byte("// changed\n")...))
	if _, err := files.Apply(t.Context(), domain, plan); err == nil {
		t.Fatal("changed source applied")
	}
	write(t, filepath.Join(domain, assembly.APIFile), []byte("version: 1\noperations: []\n"))
	if err := assembly.Generate(t.Context(), domain, false); err == nil {
		t.Fatal("accepted two sources")
	}

	if err := os.Remove(filepath.Join(domain, assembly.APIFile)); err != nil {
		t.Fatal(err)
	}
	host := t.TempDir()
	config := `version: 2
kind: system
system: shop
module: example.test/shop
modules: [{path: example.test/merchant, postgres: true}]
applications:
  shop:
    mode: postgres
    http: {default: {contract: ops}}
    session: {provider: sessions, policy: opsSession, permissions: ["merchant:detail_read","merchant:profile_read","merchant:fee_update"]}
  self:
    mode: postgres
    http: {default: {contract: self}}
    session: {provider: sessions, policy: selfSession, permissions: ["merchant:profile_read"]}
`
	write(t, filepath.Join(host, ".appkit.yml"), []byte(config))
	for _, name := range []string{"ops", "self"} {
		file := "http/" + name + ".appkit"
		src := read(t, "../gen/testdata/roles/"+file)
		src = bytes.Replace(src, []byte("@handler merchant.UpdateMerchantFee"), []byte("@middleware(CheckSession, CheckLimit)\n    @handler merchant.UpdateMerchantFee"), 1)
		write(t, filepath.Join(host, file), src)
	}
	if err := assembly.Generate(t.Context(), host, false); err != nil {
		t.Fatal(err)
	}
	testDSLTools(t, domain, host)
	testContractInstances(t, w, domain, host)
	self := string(read(t, filepath.Join(host, "cmd/self/main.go")))
	if !strings.Contains(self, "principal.tenant_id") || strings.Contains(self, "GetMerchantDetail") {
		t.Fatal(self)
	}
	write(t, filepath.Join(host, ".appkit.yml"), []byte(strings.Replace(config, "http: {default: {contract: ops}}", "http: {default: {contract: ops}}\n    exposure: {}", 1)))
	if err := assembly.Generate(t.Context(), host, false); err == nil {
		t.Fatal("accepted dual HTTP sources")
	}
}

func testContractInstances(t *testing.T, w *workspace, domain, host string) {
	t.Helper()
	for _, name := range []string{"GetMerchantProfile", "GetMerchantDetail", "UpdateMerchantFee"} {
		base := filepath.Join(domain, assembly.UseCase{Name: name}.Base("merchant"))
		if err := os.Remove(base + ".go"); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(domain, "internal/merchant/implementation.go"), read(t, "testdata/dsl_merchant.go.tmpl"))
	write(t, filepath.Join(host, "go.mod"), []byte("module example.test/shop\n\ngo 1.27.5\n"))
	write(t, filepath.Join(host, "go.sum"), w.sum)
	w.goOK(t, host, nil, "mod", "edit", "-require=example.test/merchant@v0.0.0", "-replace=example.test/merchant="+domain, "-require=github.com/forgeplex/appkit@v0.0.0", "-replace=github.com/forgeplex/appkit="+w.root)
	for target, policy := range map[string]string{"shop": "opsSession", "self": "selfSession"} {
		sdk, err := assembly.ExportTarget(t.Context(), host, assembly.ExportOptions{Domain: domain, Target: target, Kind: "go"})
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(host, "sdk", target, "sdk.go"), sdk)
		profile := "sdk.GetMerchantProfileRequest{}"
		replay := ""
		param := ""
		bindings := "bound := withTargetBindings(bootstrap.Options{})"
		imports := ""
		if target == "shop" {
			profile = "sdk.GetMerchantProfileRequest{ID:own}"
			param = ", *targetMiddleware"
			imports = `"github.com/forgeplex/appkit/httpserver"`
			bindings = string(read(t, "testdata/dsl_checks.go.tmpl"))
			replay = `
 input:=sdk.UpdateMerchantFeeRequest{ID:own,MerchantRate:"0.0150"}
 if _,err:=input.HTTPRequest(ctx,key,"");err==nil{t.Fatal("missing confirmation")}
 patch,err:=input.HTTPRequest(ctx,key,"approved")
 if err!=nil{t.Fatal(err)}
 authorize(patch)
 result:=httptest.NewRecorder()
 a.Handler().ServeHTTP(result,patch)
 var reply sdk.UpdateMerchantFeeReply
 if result.Code!=200||json.Unmarshal(result.Body.Bytes(),&reply)!=nil||reply.Data.ID!=own||result.Body.String()!=receipt{t.Fatalf("SDK replay: %d %s",result.Code,result.Body)}
 `
		}
		code := strings.NewReplacer("CHECKPARAM", param, "CHECKBINDINGS", bindings, "CHECKIMPORTS", imports, "SDKREPLAY", replay, "SDKPATH", "example.test/shop/sdk/"+target, "PROFILEREQUEST", profile, "MIGRATIONS", filepath.ToSlash(filepath.Join(domain, "db/migrations")), "POLICY", policy).Replace(string(read(t, "testdata/dsl_target_test.go.tmpl")))
		write(t, filepath.Join(host, "cmd", target, "surface_test.go"), []byte(code))
	}
	w.goOK(t, host, nil, "mod", "tidy")
	logs := w.goOK(t, host, nil, "test", "-count=1", "-v", "./cmd/...")
	if os.Getenv("TEST_DATABASE_URL") != "" && bytes.Count(logs, []byte("--- PASS: TestSurface")) != 2 {
		t.Fatalf("missing instance results: %s", logs)
	}
}

func testDSLTools(t *testing.T, domain, host string) {
	t.Helper()
	for root, rel := range map[string]string{domain: "contract/merchant.appkit", host: "http/self.appkit"} {
		path := filepath.Join(root, rel)
		data := append([]byte("// keep this comment\n"), bytes.Replace(read(t, path), []byte("syntax ="), []byte("syntax     ="), 1)...)
		write(t, path, data)
		if err := assembly.FormatSources(t.Context(), root, true); err == nil || !bytes.Equal(read(t, path), data) {
			t.Fatal("format check changed files or missed drift")
		}
		if err := assembly.FormatSources(t.Context(), root, false); err != nil {
			t.Fatal(err)
		}
		first := read(t, path)
		if err := assembly.FormatSources(t.Context(), root, true); err != nil {
			t.Fatal(err)
		}
		if err := assembly.FormatSources(t.Context(), root, false); err != nil || !bytes.Equal(first, read(t, path)) || !bytes.Contains(first, []byte("// keep this comment")) {
			t.Fatalf("format not stable: %v", err)
		}
	}
	for _, name := range []string{"GetMerchantProfile", "GetMerchantDetail", "UpdateMerchantFee"} {
		e, err := assembly.Explain(t.Context(), host, domain, "merchant."+name)
		if err != nil {
			t.Fatal(err)
		}
		if len(e.Targets) != 2 || !e.Targets[0].Mounted || e.Targets[1].Mounted != (name == "GetMerchantProfile") || e.PermissionLocation == "" || e.ReplayWrite != (name == "UpdateMerchantFee") {
			t.Fatalf("bad explanation: %+v", e)
		}
		if name == "UpdateMerchantFee" && strings.Join(e.Targets[0].Middleware, ",") != "CheckSession,CheckLimit" {
			t.Fatalf("missing middleware %+v", e)
		}
		for _, file := range []string{e.Entry, e.Implementation, e.Test} {
			read(t, filepath.Join(domain, file))
		}
		if name == "GetMerchantProfile" && (len(e.Outputs) != 3 || e.Targets[1].Bind["id"] != "principal.tenant_id" || e.Targets[0].Bind["id"] != "body.id") {
			t.Fatalf("bad profile explanation: %+v", e)
		}
	}
	path := filepath.Join(host, "http/self.appkit")
	data := read(t, path)
	write(t, path, bytes.Replace(data, []byte("GetMerchantProfile"), []byte("GetMerchantDetail"), 1))
	_, err := assembly.Explain(t.Context(), host, domain, "merchant.GetMerchantDetail")
	if err == nil || !strings.Contains(err.Error(), "http/self.appkit:") || !strings.Contains(err.Error(), "contract/merchant.appkit:") {
		t.Fatalf("missing both source locations: %v", err)
	}
	write(t, path, data)
}
