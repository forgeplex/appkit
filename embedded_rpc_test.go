package appkit

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/forgeplex/appkit/callctx"
)

func TestEmbeddedRPCBoundary(t *testing.T) {
	if _, err := NewEmbeddedRPC(nil); err == nil {
		t.Fatal("missing verifier")
	}
	if _, err := NewEmbeddedRPC(func(http.Handler) http.Handler { return nil }); err == nil {
		t.Fatal("missing handler")
	}
	calls := 0
	target, err := NewEmbeddedRPC(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := ServicePrincipalFrom(r.Context()); ok {
				t.Fatal("service identity crossed boundary")
			}
			if _, ok := ActorFrom(r.Context()); ok {
				t.Fatal("actor crossed boundary")
			}
			if r.Header.Get(callctx.HeaderTenantID) != "" || callctx.From(r.Context()).TenantID != "" {
				t.Fatal("unverified tenant crossed boundary")
			}
			next.ServeHTTP(w, r)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	target.MountInternalService("POST /test", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	req := httptest.NewRequest("POST", "/test", nil)
	req.Header.Set(callctx.HeaderTenantID, "forged")
	ctx := WithActor(req.Context(), Actor{UserID: "outside"})
	ctx = WithServicePrincipal(ctx, ServicePrincipal{Subject: "outside"})
	req = req.WithContext(callctx.With(ctx, callctx.Meta{TenantID: "outside"}))
	for mux, status := range map[*EmbeddedRPC]int{target: 401, new(EmbeddedRPC): 503, nil: 503} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != status || calls != 0 {
			t.Fatal(rec.Code, calls)
		}
	}
}
