package authn_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/authn"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
)

func TestParseServiceKeysAndLoadPrivateKey(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})
	gotPubPEM, err := authn.ParseServicePublicKey(string(pubPEM))
	if err != nil || !gotPubPEM.Equal(pub) {
		t.Fatalf("ParseServicePublicKey PEM failed: %v", err)
	}
	gotPubB64, err := authn.ParseServicePublicKey(base64.StdEncoding.EncodeToString(pub))
	if err != nil || !gotPubB64.Equal(pub) {
		t.Fatalf("ParseServicePublicKey base64 failed: %v", err)
	}
	if _, err := authn.ParseServicePublicKey(string(pubPEM) + "\nEXTRA"); err == nil {
		t.Fatal("expected trailing PEM data to fail")
	}
	if _, err := authn.ParseServicePublicKey("not-a-key"); err == nil {
		t.Fatal("expected invalid base64 key to fail")
	}

	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})
	keyFile := filepath.Join(t.TempDir(), "svc.pem")
	if err := os.WriteFile(keyFile, privPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	gotPriv, err := authn.LoadEd25519PrivateKey(keyFile)
	if err != nil || !gotPriv.Equal(priv) {
		t.Fatalf("LoadEd25519PrivateKey failed: %v", err)
	}
	if _, err := authn.ParseEd25519PrivateKeyPEM(pubPEM); err == nil {
		t.Fatal("expected wrong PEM type to fail")
	}
}

func TestCachingServiceCredentialProviderAndSecureHTTP(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var signCalls atomic.Int32
	signer, err := authn.NewServiceSigner(authn.ServiceSignerOptions{
		Issuer:  "svc-ca",
		Subject: "bff",
		KeyID:   "k1",
		Key:     priv,
		TTL:     time.Minute,
		AuthorizeDelegation: func(ctx context.Context, _ appkit.ServicePrincipal, scope authn.ServiceDelegation) error {
			signCalls.Add(1)
			if scope.Partition == "forbidden" {
				return context.Canceled
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	now := time.Now()
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}

	prov, err := authn.NewCachingServiceCredentialProvider(signer, authn.CachingServiceCredentialOptions{
		CacheTTL:     30 * time.Second,
		RefreshAhead: 5 * time.Second,
		MaxEntries:   2,
		Now:          nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	scopeA := contract.ServiceScope{Audience: "psp", Partition: "br", TenantID: "t1"}
	c1, err := prov.ServiceCredential(t.Context(), scopeA)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := prov.ServiceCredential(t.Context(), scopeA)
	if err != nil {
		t.Fatal(err)
	}
	if c1.Token != c2.Token || signCalls.Load() != 1 {
		t.Fatalf("expected cache hit, signCalls=%d", signCalls.Load())
	}

	// Different tenant gets a distinct token.
	scopeB := contract.ServiceScope{Audience: "psp", Partition: "br", TenantID: "t2"}
	if _, err := prov.ServiceCredential(t.Context(), scopeB); err != nil {
		t.Fatal(err)
	}
	if signCalls.Load() != 2 {
		t.Fatalf("expected second sign for distinct scope, signCalls=%d", signCalls.Load())
	}

	// Advancing past CacheTTL triggers re-sign.
	advance(31 * time.Second)
	if _, err := prov.ServiceCredential(t.Context(), scopeA); err != nil {
		t.Fatal(err)
	}
	if signCalls.Load() != 3 {
		t.Fatalf("expected refresh after CacheTTL, signCalls=%d", signCalls.Load())
	}

	// Cancelled context fails before returning cached token.
	cctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := prov.ServiceCredential(cctx, scopeA); err == nil {
		t.Fatal("expected cancelled context error")
	}

	// End-to-end with AllowInsecureHTTP + ServiceVerifier.Middleware.
	verifier, err := authn.NewServiceVerifier(authn.ServiceVerifierOptions{
		Audience: "psp",
		Issuers: map[string]authn.ServiceIssuer{
			"svc-ca": {
				Keys:     map[string]ed25519.PublicKey{"k1": pub},
				Subjects: []string{"bff"},
			},
		},
		AuthorizeDelegation: authn.ServiceDelegationAuthorizerFunc(func(context.Context, appkit.ServicePrincipal, authn.ServiceDelegation) error {
			return nil
		}).AuthorizeDelegation,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(verifier.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := appkit.ServicePrincipalFrom(r.Context())
		meta := callctx.From(r.Context())
		if !ok || p.Subject != "bff" || meta.Partition != "br" || meta.TenantID != "t1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	})))
	defer srv.Close()

	hc, err := contract.NewSecureHTTPClient(srv.URL, contract.SecureClientOptions{
		Audience:          "psp",
		Credentials:       prov,
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hc.CloseIdleConnections()

	reqCtx := callctx.With(t.Context(), callctx.Meta{Partition: "br", TenantID: "t1"})
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, srv.URL, nil)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}
