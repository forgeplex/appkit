package authn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
)

func TestRPCReadBinding(t *testing.T) {
	verifier, signer, _, _ := serviceFixture(t, allowServiceScope)
	const path = "/read"
	const payload = `{"id":"one"}`
	digest, err := contract.RequestDigest("POST", path, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	d := RPCDelegation{System: "records", Method: "Browse", Recipient: "reader", Purpose: "reports", User: "u", Organization: "team", Issued: time.Now().Add(-time.Minute).Unix(), Expires: time.Now().Add(time.Minute).Unix(), Digest: digest}
	raw, exp, err := signer.sign(t.Context(), "ledger", ServiceDelegation{}, &d)
	if err != nil || exp.After(time.Now().Add(rpcTTL)) {
		t.Fatal(err)
	}
	if _, _, err := verifier.verify(t.Context(), raw); err == nil {
		t.Fatal("bound token accepted for generic verification")
	}
	verifier.rpc = func(ctx context.Context, p appkit.ServicePrincipal, g RPCDelegation, route string, body []byte) (string, error) {
		if p.Subject != "orders" || route != path || string(body) != payload || g != d {
			t.Fatal("unexpected binding")
		}
		return "records:read_all", nil
	}
	var saved context.Context
	handler := verifier.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := appkit.ActorFrom(r.Context()); ok {
			t.Fatal("raw actor forwarded")
		}
		for _, method := range []string{"Other", "Browse"} {
			_, err := contract.Call(r.Context(), "records", method, 0, func(c context.Context) (bool, error) {
				user, ok := appkit.DelegatedRPCUser(c, "records", method, "records:read_all")
				if ok != (method == "Browse") || ok && user != "u" || appkit.ServiceRPCAllowed(c, "records", method) {
					t.Fatal("wrong method or identity")
				}
				if _, ok := appkit.DelegatedRPCUser(c, "records", method, "records:write"); ok {
					t.Fatal("wrong permission")
				}
				if _, ok := appkit.DelegatedRPCUser(callctx.Merge(c, callctx.Meta{TenantID: "other"}), "records", method, "records:read_all"); ok {
					t.Fatal("changed scope")
				}
				if ok {
					saved = c
				}
				return contract.Call(c, "records", method, 0, func(next context.Context) (bool, error) {
					if _, ok := appkit.DelegatedRPCUser(next, "records", method, "records:read_all"); ok {
						t.Fatal("second hop")
					}
					return true, nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		w.WriteHeader(204)
	}))
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{{"POST", path, payload, 204}, {"GET", path, payload, 403}, {"POST", path, "{}", 403}, {"POST", "/other", payload, 403}, {"POST", path + "?id=other", payload, 403}} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set(HeaderServiceAuthorization, "Bearer "+raw)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
	}
	if saved == nil {
		t.Fatal("method not reached")
	}
	if _, ok := appkit.DelegatedRPCUser(saved, "records", "Browse", "records:read_all"); ok {
		t.Fatal("expired call")
	}
	d.Expires = time.Now().Add(-time.Second).Unix()
	if _, _, err := signer.sign(t.Context(), "ledger", ServiceDelegation{}, &d); err == nil {
		t.Fatal("expired user accepted")
	}
}

func TestBoundPlatformReadLocal(t *testing.T) {
	var b RPCBinding
	const code = "records:read_all"
	d := RPCDelegation{System: "records", Method: "Browse", Recipient: "reader", Purpose: "reports", User: "u", Issued: time.Now().Unix(), Expires: time.Now().Add(time.Minute).Unix()}
	for _, bad := range []context.Context{callctx.With(t.Context(), callctx.Meta{TenantID: "narrow"}), appkit.WithActor(t.Context(), appkit.Actor{UserID: "other"}), appkit.WithServicePrincipal(t.Context(), appkit.ServicePrincipal{Subject: "service"})} {
		if _, err := b.BindPlatformRead(bad, d, code); err == nil {
			t.Fatal("mixed or narrow")
		}
	}
	c, err := b.BindPlatformRead(t.Context(), d, code)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"Browse", "Other"} {
		_, err := contract.Call(c, "records", method, 0, func(scope context.Context) (bool, error) {
			if appkit.PlatformRPCUserAllowed(scope, "records", method, code) != (method == "Browse") || appkit.ServiceRPCAllowed(scope, "records", method) {
				t.Fatal("wrong permission")
			}
			if _, ok := appkit.DelegatedRPCUser(scope, "records", method, code); ok {
				t.Fatal("service impersonation")
			}
			return true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRPCProviderPairingAndNoFurtherHop(t *testing.T) {
	v, s, _, _ := serviceFixture(t, allowServiceScope)
	v.rpc = func(context.Context, appkit.ServicePrincipal, RPCDelegation, string, []byte) (string, error) {
		return "", nil
	}
	var bound, generic RPCBinding
	provider, e := NewCachingServiceCredentialProvider(s, CachingServiceCredentialOptions{})
	if e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewTLSServer(v.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, err := contract.Call(r.Context(), "books", "Read", 0, func(c context.Context) (bool, error) { return appkit.ServiceRPCAllowed(c, "books", "Read"), nil })
		if err != nil || !ok {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(204)
	})))
	defer srv.Close()
	d := RPCDelegation{System: "books", Method: "Read", Purpose: "review", Recipient: "books"}
	ctx := bound.Bind(t.Context(), d)
	for _, tc := range []struct {
		name     string
		provider contract.ServiceCredentialProvider
		ctx      context.Context
		want     int
	}{
		{"paired", bound.Provider(provider), ctx, 204},
		{"generic", provider, ctx, 0},
		{"wrong pair", generic.Provider(provider), ctx, 0},
		{"ordinary", bound.Provider(provider), t.Context(), 403},
		{"wrong hop", bound.Provider(provider), contract.Firewall(ctx), 403},
	} {
		hc, e := contract.NewSecureHTTPClient(srv.URL, contract.SecureClientOptions{HTTPClient: srv.Client(), Audience: "ledger", Credentials: tc.provider})
		if e != nil {
			t.Fatal(e)
		}
		status, e := contract.Call(tc.ctx, "books", "Read", 0, func(c context.Context) (int, error) {
			req, err := http.NewRequestWithContext(c, "POST", srv.URL+"/read", strings.NewReader("{}"))
			if err != nil {
				return 0, err
			}
			resp, err := hc.Do(req)
			if err != nil {
				return 0, err
			}
			defer resp.Body.Close()
			return resp.StatusCode, nil
		})
		if status != tc.want || (tc.want == 0) != (e != nil) {
			t.Errorf("%s status=%d err=%v", tc.name, status, e)
		}
	}
}
