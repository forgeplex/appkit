package bootstrap

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/forgeplex/appkit/bootstrap/entry"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/authn"
	"github.com/forgeplex/appkit/bootstrap/internal/launch"
	"github.com/forgeplex/appkit/config"
)

func serviceConfigFixture(t *testing.T) (launch.ServiceVerifierConfig, ed25519.PrivateKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return launch.ServiceVerifierConfig{Audience: "catalog", Issuers: []launch.ServiceIssuerConfig{{
		Issuer: "https://issuer.example.test", Subjects: []string{"gateway"},
		Keys: []launch.ServiceKeyConfig{{ID: "key.1", PublicKey: base64.StdEncoding.EncodeToString(pub)}},
	}}}, key
}

func TestServicePublicKeyEncodings(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	validPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	for _, raw := range []string{validPEM, base64.StdEncoding.EncodeToString(pub)} {
		got, err := launch.ServicePublicKey(raw)
		if err != nil || !pub.Equal(got) {
			t.Fatalf("public key roundtrip: %v", err)
		}
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	privatePEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}))
	for _, raw := range []string{"", "malformed-secret", privatePEM, base64.StdEncoding.EncodeToString(key), validPEM + validPEM, validPEM + "trailing", "prefix\n" + validPEM} {
		_, err := launch.ServicePublicKey(raw)
		if err == nil {
			t.Fatal("invalid key was accepted")
		}
		if raw != "" && strings.Contains(err.Error(), raw) {
			t.Fatal("error exposes configuration value")
		}
	}
}

func TestServiceConfigurationRejectsInvalidTrustAndScope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		modify func(*launch.ServiceVerifierConfig)
	}{
		{"empty", func(c *launch.ServiceVerifierConfig) { *c = launch.ServiceVerifierConfig{} }},
		{"duplicate issuer", func(c *launch.ServiceVerifierConfig) { c.Issuers = append(c.Issuers, c.Issuers[0]) }},
		{"duplicate kid", func(c *launch.ServiceVerifierConfig) {
			c.Issuers[0].Keys = append(c.Issuers[0].Keys, c.Issuers[0].Keys[0])
		}},
		{"no subjects", func(c *launch.ServiceVerifierConfig) { c.Issuers[0].Subjects = nil }},
		{"unknown delegation subject", func(c *launch.ServiceVerifierConfig) {
			c.Delegations = []launch.ServiceDelegationRule{{Issuer: c.Issuers[0].Issuer, Subject: "other", TenantID: "tenant"}}
		}},
		{"wildcard scope", func(c *launch.ServiceVerifierConfig) {
			c.Delegations = []launch.ServiceDelegationRule{{Issuer: c.Issuers[0].Issuer, Subject: "gateway", TenantID: "*"}}
		}},
		{"invalid scope", func(c *launch.ServiceVerifierConfig) {
			c.Delegations = []launch.ServiceDelegationRule{{Issuer: c.Issuers[0].Issuer, Subject: "gateway", TenantID: "tenant\nforged"}}
		}},
		{"empty scope", func(c *launch.ServiceVerifierConfig) {
			c.Delegations = []launch.ServiceDelegationRule{{Issuer: c.Issuers[0].Issuer, Subject: "gateway"}}
		}},
		{"duplicate scope", func(c *launch.ServiceVerifierConfig) {
			rule := launch.ServiceDelegationRule{Issuer: c.Issuers[0].Issuer, Subject: "gateway", TenantID: "tenant"}
			c.Delegations = []launch.ServiceDelegationRule{rule, rule}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := serviceConfigFixture(t)
			tc.modify(&cfg)
			if _, err := cfg.Verifier(); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}
}

func TestConfiguredDelegationMatchesExactTuple(t *testing.T) {
	cfg, key := serviceConfigFixture(t)
	cfg.Delegations = []launch.ServiceDelegationRule{{Issuer: cfg.Issuers[0].Issuer, Subject: "gateway", TenantID: "tenant-a", MerchantID: "merchant-a"}}
	v, err := cfg.Verifier()
	if err != nil {
		t.Fatal(err)
	}
	// This test issuer deliberately signs every requested scope. The recipient's
	// independent allowlist must reject anything other than its exact tuple.
	signer, err := authn.NewServiceSigner(authn.ServiceSignerOptions{Issuer: cfg.Issuers[0].Issuer, Subject: "gateway", KeyID: "key.1", Key: key,
		AuthorizeDelegation: func(context.Context, appkit.ServicePrincipal, authn.ServiceDelegation) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	h := v.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, tc := range []struct {
		scope authn.ServiceDelegation
		want  int
	}{
		{authn.ServiceDelegation{}, http.StatusNoContent},
		{authn.ServiceDelegation{TenantID: "tenant-a", MerchantID: "merchant-a"}, http.StatusNoContent},
		{authn.ServiceDelegation{TenantID: "tenant-b", MerchantID: "merchant-a"}, http.StatusUnauthorized},
		{authn.ServiceDelegation{TenantID: "tenant-a"}, http.StatusUnauthorized},
		{authn.ServiceDelegation{TenantID: "tenant-a", MerchantID: "merchant-b"}, http.StatusUnauthorized},
	} {
		raw, err := signer.Sign(t.Context(), cfg.Audience, tc.scope)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/internal", nil)
		r.Header.Set(authn.HeaderServiceAuthorization, "Bearer "+raw)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("scope=%+v status=%d want=%d", tc.scope, w.Code, tc.want)
		}
	}
}

func TestRunLoadsServiceConfigBeforeModuleAssembly(t *testing.T) {
	cfg, _ := serviceConfigFixture(t)
	path := filepath.Join(t.TempDir(), "service.yaml")
	yaml := fmt.Sprintf(`env: dev
security:
  mode: internal_service
  service:
    audience: catalog
    max_ttl: 2m
    clock_skew: 5s
    issuers:
      - issuer: https://issuer.example.test
        subjects: [gateway]
        keys:
          - id: key.1
            public_key: %s
    delegations:
      - issuer: https://issuer.example.test
        subject: gateway
        tenant_id: tenant-a
        permissions: [catalog:read]
`, cfg.Issuers[0].Keys[0].PublicKey)
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load[launch.RuntimeSecurityConfig](config.Options{Files: []string{path}})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Security.Service == nil || loaded.Security.Service.MaxTTL != 2*time.Minute || loaded.Security.Service.ClockSkew != 5*time.Second || loaded.Security.Service.Issuers[0].Issuer != "https://issuer.example.test" || loaded.Security.Service.Issuers[0].Keys[0].ID != "key.1" {
		t.Fatal("service configuration mapping drifted")
	}
	grants := loaded.Security.Service.Delegations
	if len(grants) != 1 || len(grants[0].Permissions) != 1 || grants[0].Permissions[0] != "catalog:read" {
		t.Fatal("delegation permissions mapping drifted")
	}
	assembled := errors.New("expected assembly sentinel")
	o := Options{Service: "serviceload", Modules: func(Deps) ([]appkit.Module, error) { return nil, nil }, Minimal: func(Deps) ([]appkit.Module, error) { return nil, assembled }}
	err = exerciseProgram(t.Context(), o, entry.Flags{Minimal: true, ConfigFile: path})
	if !errors.Is(err, assembled) {
		t.Fatalf("configured Verifier did not reach module assembly: %v", err)
	}
	service, _ := serviceSecurityFixture(t)
	err = exerciseProgram(t.Context(), o, entry.Flags{Minimal: true, ConfigFile: path}, service)
	if err == nil || !strings.Contains(err.Error(), "不能同时配置") {
		t.Fatalf("ambiguous Verifier accepted: %v", err)
	}
}

func TestDynamicServiceDelegationAuthorizer(t *testing.T) {
	cfg, _ := serviceConfigFixture(t)
	cfg.Delegations = []launch.ServiceDelegationRule{
		{Issuer: cfg.Issuers[0].Issuer, Subject: "gateway", TenantID: "merchant-1"},
	}

	// Dynamic authorizer overrides declarative rules when rules are absent, and rejects conflicts.
	badCfg := cfg
	if _, err := badCfg.VerifierWithPolicy(func(context.Context, appkit.ServicePrincipal, authn.ServiceDelegation) error { return nil }); err == nil {
		t.Fatal("expected conflict between declarative delegations and dynamic authorizer")
	}
	dynCfg, dynKey := serviceConfigFixture(t)
	dynSigner, err := authn.NewServiceSigner(authn.ServiceSignerOptions{
		Issuer: dynCfg.Issuers[0].Issuer, Subject: "gateway", KeyID: "key.1", Key: dynKey,
		AuthorizeDelegation: func(context.Context, appkit.ServicePrincipal, authn.ServiceDelegation) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	sec := SecurityOptions{
		ServiceDelegationAuthorizer: authn.ServiceDelegationAuthorizerFunc(func(_ context.Context, _ appkit.ServicePrincipal, scope authn.ServiceDelegation) error {
			if scope.TenantID == "dyn-tenant" {
				return nil
			}
			return errors.New("denied")
		}),
	}
	if err := applyDeclarativeServiceSecurity("test", &dynCfg, &sec); err != nil {
		t.Fatal(err)
	}
	if sec.ServiceVerifier == nil {
		t.Fatal("expected ServiceVerifier constructed via ServiceDelegationAuthorizer")
	}
	hDyn := sec.ServiceVerifier.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	rawOK, _ := dynSigner.Sign(t.Context(), dynCfg.Audience, authn.ServiceDelegation{TenantID: "dyn-tenant"})
	rOK := httptest.NewRequest(http.MethodGet, "/internal", nil)
	rOK.Header.Set(authn.HeaderServiceAuthorization, "Bearer "+rawOK)
	wOK := httptest.NewRecorder()
	hDyn.ServeHTTP(wOK, rOK)
	if wOK.Code != http.StatusNoContent {
		t.Fatalf("dynamic authorizer status=%d want=204", wOK.Code)
	}
	rawDeny, _ := dynSigner.Sign(t.Context(), dynCfg.Audience, authn.ServiceDelegation{TenantID: "other"})
	rDeny := httptest.NewRequest(http.MethodGet, "/internal", nil)
	rDeny.Header.Set(authn.HeaderServiceAuthorization, "Bearer "+rawDeny)
	wDeny := httptest.NewRecorder()
	hDyn.ServeHTTP(wDeny, rDeny)
	if wDeny.Code != http.StatusUnauthorized {
		t.Fatalf("dynamic authorizer denied status=%d want=401", wDeny.Code)
	}
}

func TestServiceOperationRecipientPermissions(t *testing.T) {
	cfg, key := serviceConfigFixture(t)
	issuer := cfg.Issuers[0].Issuer
	rule := launch.ServiceDelegationRule{Issuer: issuer, Subject: "gateway", TenantID: "tenant", Permissions: []string{"files:read", "files:approve"}}
	other := rule
	other.MerchantID = "shop"
	other.Permissions = nil
	cfg.Delegations = []launch.ServiceDelegationRule{rule, other}
	verifier, err := cfg.Verifier()
	if err != nil {
		t.Fatal(err)
	}
	rule.Permissions[0] = "files:write"
	signer, err := authn.NewServiceSigner(authn.ServiceSignerOptions{Issuer: issuer, Subject: "gateway", KeyID: "key.1", Key: key, AuthorizeDelegation: func(context.Context, appkit.ServicePrincipal, authn.ServiceDelegation) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	var called int
	m := appkit.ModuleFunc("files", func(r *appkit.Registry) error {
		for _, name := range []string{"read", "write", "approve"} {
			code := "files:" + name
			r.Permissions(appkit.PermissionDecl{Code: code, Name: name, Category: "files", Challenge: name == "approve"})
			r.MountOperation(name, "GET /"+name, code, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called++
				a, ok := appkit.ActorFrom(r.Context())
				if !ok || a.UserID != "gateway" || a.TenantID != "tenant" || !a.StepUpAt.IsZero() || len(a.Perms) != 2 || a.Perms[0] != "files:read" {
					t.Error("unexpected operation actor")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
		}
		r.MountInternalService("GET /internal", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := appkit.ActorFrom(r.Context()); ok {
				t.Error("service permissions became a user identity outside the operation")
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		return nil
	})
	a := appkit.New([]appkit.Module{m}, appkit.Security(appkit.SecurityInternalService), appkit.Middleware(verifier.Middleware), appkit.ExposeOperations(
		appkit.OperationBinding{Operation: "files.read", Audience: "service"}, appkit.OperationBinding{Operation: "files.write", Audience: "service"}, appkit.OperationBinding{Operation: "files.approve", Audience: "service"}))
	if err := a.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, tenant, merchant string
		want                   int
	}{
		{"/read", "tenant", "", 204}, {"/write", "tenant", "", 403}, {"/approve", "tenant", "", 403},
		{"/read", "tenant", "shop", 403}, {"/read", "other", "", 401}, {"/read", "", "", 403}, {"/internal", "tenant", "", 204},
	} {
		raw, err := signer.Sign(t.Context(), cfg.Audience, authn.ServiceDelegation{TenantID: tc.tenant, MerchantID: tc.merchant})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, nil)
		r.Header.Set(authn.HeaderServiceAuthorization, "Bearer "+raw)
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v status %d %s", tc, w.Code, w.Body.String())
		}
	}
	if called != 1 {
		t.Fatalf("business calls %d", called)
	}
	for _, bad := range [][]string{{""}, {"files:*"}, {"files:read", "files:read"}, {"files: read"}} {
		cfg.Delegations[0].Permissions = bad
		if _, err := cfg.Verifier(); err == nil {
			t.Fatalf("accepted permission list %q", bad)
		}
	}
}
