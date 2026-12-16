package appkit

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSignedOperationOrder(t *testing.T) {
	raw := []byte(" { \"id\" : \"a\" }\n")
	verifications, calls := 0, 0
	seen := map[string]bool{}
	module := ModuleFunc("catalog", func(r *Registry) error {
		r.Permissions(PermissionDecl{Code: "catalog:create", Name: "create", Category: "catalog"})
		r.AuthScheme(AuthSchemeDecl{Name: "signed", DisplayName: "test", Mechanism: "test"}, func(policy string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				verifications++
				data, err := io.ReadAll(req.Body)
				if err != nil || !bytes.Equal(data, raw) {
					w.WriteHeader(401)
					return
				}
				nonce := req.Header.Get("Test-Nonce")
				if nonce == "" || seen[nonce] {
					w.WriteHeader(401)
					return
				}
				seen[nonce] = true
				ctx := WithAuthPrincipal(req.Context(), AuthPrincipal{Scheme: "signed", Policy: policy, SubjectID: "svc"})
				ctx = WithActor(ctx, Actor{UserID: "svc", Perms: []string{"catalog:create"}})
				next.ServeHTTP(w, req.WithContext(ctx))
			})
		})
		r.AuthPolicies(AuthPolicyDecl{Scheme: "signed", Code: "create", Name: "create", Category: "catalog"})
		r.MountOperation("Create", "POST /catalog", "catalog:create", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls++
			data, err := io.ReadAll(req.Body)
			if err != nil || !bytes.Equal(data, raw) {
				t.Error("changed body")
			}
			w.WriteHeader(201)
		}))
		return nil
	})
	a := New([]Module{module}, Security(SecurityMixed), ExposeOperations(OperationBinding{Operation: "catalog.Create", Audience: "api", Provider: "catalog", Scheme: "signed", Policy: "create"}))
	if err := a.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body                []byte
		nonce               string
		status, auth, calls int
	}{
		{make([]byte, operationBodyLimit+1), "large", 413, 0, 0},
		{bytes.TrimSpace(raw), "changed", 401, 1, 0},
		{raw, "once", 201, 2, 1},
		{raw, "once", 401, 3, 1},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/catalog", bytes.NewReader(tc.body))
		req.ContentLength = -1
		req.Header.Set("Test-Nonce", tc.nonce)
		a.Handler().ServeHTTP(w, req)
		if w.Code != tc.status || verifications != tc.auth || calls != tc.calls {
			t.Fatalf("%s: %d %d %d", tc.nonce, w.Code, verifications, calls)
		}
	}
}
