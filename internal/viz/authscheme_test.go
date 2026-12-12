package viz

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanAndLintMountAuthScheme(t *testing.T) {
	tmp := t.TempDir()
	sysDir := filepath.Join(tmp, "demo-sys")
	if err := os.MkdirAll(filepath.Join(sysDir, "internal", "gw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysDir, "go.mod"), []byte("module github.com/forgeplex/demo-sys\n\ngo 1.25.0\n\nrequire github.com/forgeplex/appkit v0.18.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysDir, ".appkit.yml"), []byte("version: 2\nkind: system\nsystem: demo\nmodule: github.com/forgeplex/demo-sys\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sysDir, "cmd", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysDir, "cmd", "demo", "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	gwSrc := `package gw

import (
	"net/http"
	"github.com/forgeplex/appkit"
)

const (
	SchemeMerchantAPI = "merchant-api"
	PolicyPayinCreate = "payin_create"
)

var MerchantScheme = appkit.AuthSchemeDecl{
	Name:        SchemeMerchantAPI,
	DisplayName: "Merchant Open API",
	Mechanism:   "HMAC-SHA256 / Ed25519",
}

func Policies() []appkit.AuthPolicyDecl {
	return []appkit.AuthPolicyDecl{
		{
			Scheme:   SchemeMerchantAPI,
			Code:     PolicyPayinCreate,
			Name:     "Create Payin",
			Category: "collection",
			Scopes:   []string{"invoice:write"},
			Flags:    []string{"rate-limit:write"},
		},
	}
}

func Register(reg *appkit.Registry) {
	// @route Create payment intent
	reg.MountAuthScheme("POST /v1/payment_intents", SchemeMerchantAPI, PolicyPayinCreate, Idempotent("collection", handleCreate))
	// @route Route with dynamic policy variable (must not false-positive)
	mountDynamic := func(schemeVar, policyVar string) {
		reg.MountAuthScheme("POST /v1/dynamic", schemeVar, policyVar, http.HandlerFunc(handleCreate))
	}
	mountDynamic(SchemeMerchantAPI, PolicyPayinCreate)
	// @route Route with undeclared policy
	reg.MountAuthScheme("POST /v1/typo", SchemeMerchantAPI, "missing_policy", http.HandlerFunc(handleCreate))
	// @route Legacy public v1 route
	reg.MountPublic("GET /v1/legacy", http.HandlerFunc(handleCreate))
	// @route Genuine public endpoint
	reg.MountPublic("GET /public/v1/status", http.HandlerFunc(handleCreate))
}

func Idempotent(_ string, fn http.HandlerFunc) http.Handler { return fn }
func handleCreate(w http.ResponseWriter, r *http.Request) {}
`
	if err := os.WriteFile(filepath.Join(sysDir, "internal", "gw", "routes.go"), []byte(gwSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	snap, err := ScanWorkspace(tmp)
	if err != nil {
		t.Fatalf("ScanWorkspace: %v", err)
	}
	if len(snap.Repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(snap.Repos))
	}
	repo := snap.Repos[0]
	if len(repo.AuthSchemes) != 1 || repo.AuthSchemes[0].Name != "merchant-api" {
		t.Fatalf("unexpected AuthSchemes: %+v", repo.AuthSchemes)
	}
	if len(repo.AuthPolicies) != 1 || repo.AuthPolicies[0].Code != "payin_create" || repo.AuthPolicies[0].BoundRoutes != 1 {
		t.Fatalf("unexpected AuthPolicies: %+v", repo.AuthPolicies)
	}

	var foundPayin bool
	for _, rt := range repo.Routes {
		if rt.Pattern == "/v1/payment_intents" {
			foundPayin = true
			if rt.Security != "api-auth" || rt.AuthScheme != "merchant-api" || rt.AuthPolicy != "payin_create" {
				t.Fatalf("unexpected payin route: %+v", rt)
			}
			if rt.Handler != "handleCreate" {
				t.Fatalf("expected unwrapped handler handleCreate, got %q", rt.Handler)
			}
		}
	}
	if !foundPayin {
		t.Fatalf("did not find /v1/payment_intents in scanned routes: %+v", repo.Routes)
	}

	rep := BuildUnifiedLintReport(snap, LintOptions{})
	var sawUndeclaredPolicy, sawPublicAPI bool
	for _, iss := range rep.Issues {
		if iss.Target == "POST /v1/dynamic" && (iss.Rule == "auth-undeclared-scheme" || iss.Rule == "auth-undeclared-policy") {
			t.Fatalf("dynamic scheme/policy variable must not trigger false-positive error: %+v", iss)
		}
		if iss.Rule == "auth-undeclared-policy" && iss.Severity == "error" {
			sawUndeclaredPolicy = true
		}
		if iss.Rule == "route-public-api-path" && iss.Severity == "warning" && iss.Target == "GET /v1/legacy" {
			sawPublicAPI = true
		}
		if iss.Rule == "route-public-api-path" && iss.Target == "GET /public/v1/status" {
			t.Fatalf("genuine /public/v1/* route must not trigger route-public-api-path")
		}
	}
	if !sawUndeclaredPolicy {
		t.Fatalf("expected auth-undeclared-policy error, got issues: %+v", rep.Issues)
	}
	if !sawPublicAPI {
		t.Fatalf("expected route-public-api-path warning on GET /v1/legacy, got issues: %+v", rep.Issues)
	}
}
