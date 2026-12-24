package httpserver

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
)

func TestAdmissionBusinessValue(t *testing.T) {
	type note struct{ private string }
	var key, other AdmissionKey[note]
	meta := callctx.Meta{RequestID: "root", TenantID: "org", Caller: "gateway"}
	ctx := callctx.With(t.Context(), meta)
	ctx = appkit.WithActor(ctx, appkit.Actor{UserID: "user", TenantID: "org", Perms: []string{"catalog:read"}})
	ctx = appkit.WithServicePrincipal(ctx, appkit.ServicePrincipal{Subject: "internal", TenantID: "org", OperationPermissions: []string{"read"}, Audience: []string{"catalog"}})
	ctx = appkit.WithAuthPrincipal(ctx, appkit.AuthPrincipal{Scheme: "example", SubjectID: "external", TenantID: "org", Scopes: []string{"read"}})
	expiry := time.Now().Add(time.Minute)
	ctx = appkit.WithIdentityExpiry(ctx, expiry)
	r := httptest.NewRequestWithContext(ctx, "POST", "/items/7?item=2", strings.NewReader("original"))
	r.SetPathValue("@user", "private")
	r.URL.User = url.User("original")
	r.Header.Set("Accept", "application/json")
	r.Header.Add("X-Forwarded-For", "192.0.2.1")
	r.Header.Add("X-Forwarded-For", "192.0.2.2")
	r.Header.Set("X-Tenant-Id", "untrusted")
	r.Header.Set("Authorization", "private")
	r.Header.Set("X-Receipt", "first")

	identities := func(ctx context.Context) appkit.Actor {
		t.Helper()
		a, user := appkit.ActorFrom(ctx)
		s, service := appkit.ServicePrincipalFrom(ctx)
		p, external := appkit.AuthPrincipalFrom(ctx)
		e, valid := appkit.IdentityExpiryFrom(ctx)
		if !user || a.UserID != "user" || a.TenantID != "org" || !slices.Equal(a.Perms, []string{"catalog:read"}) ||
			!service || s.Subject != "internal" || s.TenantID != "org" || s.OperationPermissions[0] != "read" || s.Audience[0] != "catalog" ||
			!external || p.TenantID != "org" || p.SubjectID != "external" || p.Scopes[0] != "read" ||
			!valid || e != expiry || callctx.From(ctx) != meta || ctx.Done() != r.Context().Done() {
			t.Fatal("trusted identity or lifetime changed")
		}
		p.Scopes[0], s.OperationPermissions[0], s.Audience[0] = "changed", "changed", "changed"
		return a
	}
	check := func(ctx context.Context, req AdmissionRequest) (Permit, error) {
		a := identities(ctx)
		a.Perms[0] = "changed"
		if req.Pattern != "POST /items/{id}" || req.PathValue("id") != "7" || req.PathValue("@user") != "" ||
			req.RemoteAddr != r.RemoteAddr || req.Accept != "application/json" || req.RequestID() != "root" {
			t.Fatal("routing snapshot")
		}
		values := req.HeaderValues("x-forwarded-for")
		if !slices.Equal(values, []string{"192.0.2.1", "192.0.2.2"}) || req.Header("X-Forwarded-For") != "" ||
			req.HeaderValues("X-Tenant-ID") != nil || req.HeaderValues("Authorization") != nil {
			t.Fatal("header access")
		}
		values[0] = "edited"
		*req.URL.User = *url.User("edited")
		req.URL.RawQuery = "changed=1"
		if err := req.SetResponseHeader("X-Receipt", "second"); err != nil {
			t.Fatal(err)
		}
		if err := key.Set(req, note{"private-business-value"}); err != nil {
			t.Fatal(err)
		}
		if _, ok := key.From(ctx); ok {
			t.Fatal("staged value visible before approval")
		}
		return Permit{}, req.AfterResponse(func(ctx context.Context, e Response) {
			a := identities(ctx)
			a.Perms[0] = "post"
			x, ok := key.From(ctx)
			if !ok || x.private == "" || e.Status != 202 {
				t.Fatal("observer lost binding")
			}
		})
	}
	verify := func(ctx context.Context) {
		t.Helper()
		identities(ctx)
		value, ok := key.From(ctx)
		if _, leaked := other.From(ctx); leaked || !ok || value.private != "private-business-value" || strings.Contains(fmt.Sprint(ctx), value.private) {
			t.Fatal("value isolation")
		}
		if _, leaked := key.From(contract.Firewall(ctx)); leaked {
			t.Fatal("local value crossed a contract boundary")
		}
	}
	verifyStep := func(ctx context.Context, req AdmissionRequest) (Permit, error) {
		verify(ctx)
		return Permit{}, req.SetResponseHeader("Cache-Control", "no-store")
	}
	var calls int
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		verify(r.Context())
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "original" || r.URL.User.Username() != "original" ||
			r.URL.RawQuery != "item=2" || r.Header.Get("X-Forwarded-For") != "192.0.2.1" ||
			r.Header.Get("X-Receipt") != "first" || r.PathValue("id") != "7" || r.PathValue("@user") != "private" {
			t.Fatal("request mutation")
		}
		w.WriteHeader(202)
	})
	mux := http.NewServeMux()
	mux.Handle("POST /items/{id}", Admit(nil, check)(Admit(nil, verifyStep)(handler)))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if calls != 1 || w.Code != 202 || w.Header().Get("X-Receipt") != "second" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("handler calls %d, status %d, headers %v", calls, w.Code, w.Header())
	}
	identities(ctx)
	if _, leaked := key.From(ctx); leaked {
		t.Fatal("business value escaped to caller")
	}
}

func TestAdmissionAfterResponse(t *testing.T) {
	for _, tc := range []struct {
		deny, want string
		status     int
	}{
		{"", "a b handler after-b release-b after-a release-a", 202},
		{"b", "a b after-b release-b after-a release-a", 409},
		{"a", "a after-a release-a", 409},
	} {
		var events []string
		var key AdmissionKey[string]
		step := func(name string) Admission {
			return func(ctx context.Context, req AdmissionRequest) (Permit, error) {
				events = append(events, name)
				req.OnRelease(func() { events = append(events, "release-"+name) })
				if err := req.AfterResponse(func(ctx context.Context, e Response) {
					if _, ok := key.From(ctx); ok || e.Method != "POST" || e.Path != "/route" || e.Status != tc.status {
						t.Fatal(e)
					}
					events = append(events, "after-"+name)
				}); err != nil {
					t.Fatal(err)
				}
				if name == tc.deny {
					if err := key.Set(req, "not admitted"); err != nil {
						t.Fatal(err)
					}
					return Permit{}, RejectJSON(409, []byte("{}"))
				}
				return Permit{}, nil
			}
		}
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			events = append(events, "handler")
			w.WriteHeader(202)
		})
		w := httptest.NewRecorder()
		Admit(nil, step("a"))(Admit(nil, step("b"))(next)).ServeHTTP(w, httptest.NewRequest("POST", "/route?key=value", nil))
		if w.Code != tc.status || strings.Join(events, " ") != tc.want {
			t.Fatalf("%d %v", w.Code, events)
		}
	}
}

func TestAdmissionResponseErrorsStopDispatch(t *testing.T) {
	var key AdmissionKey[int]
	var missing *AdmissionKey[int]
	for name, bad := range map[string]func(AdmissionRequest) error{
		"duplicate binding": func(r AdmissionRequest) error { _ = key.Set(r, 1); return key.Set(r, 2) },
		"missing key":       func(r AdmissionRequest) error { return missing.Set(r, 1) },
		"empty callback":    func(r AdmissionRequest) error { return r.AfterResponse(nil) },
		"two observers": func(r AdmissionRequest) error {
			fn := func(context.Context, Response) {}
			_ = r.AfterResponse(fn)
			return r.AfterResponse(fn)
		},
		"reserved": func(r AdmissionRequest) error { return r.SetResponseHeader("X-Actor-Tenant", "other") },
		"trace":    func(r AdmissionRequest) error { return r.SetResponseHeader("X-Request-Id", "forged") },
		"framing":  func(r AdmissionRequest) error { return r.SetResponseHeader("Content-Length", "1") },
		"cache":    func(r AdmissionRequest) error { return r.SetResponseHeader("Cache-Control", "public") },
		"newline":  func(r AdmissionRequest) error { return r.SetResponseHeader("X-Field", "value\r\nBad: yes") },
		"proxy":    func(r AdmissionRequest) error { return r.SetResponseHeader("X-Accel-Redirect", "/private") },
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			check := func(_ context.Context, req AdmissionRequest) (Permit, error) {
				_ = req.SetResponseHeader("X-Receipt", "staged")
				if bad(req) == nil {
					t.Fatal("invalid request accepted")
				}
				return Permit{}, nil
			}
			Admit(nil, check)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Fatal("unexpected dispatch")
			})).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
			if w.Code != 500 || w.Header().Get("X-Receipt") != "" {
				t.Fatal(w.Code, w.Header())
			}
		})
	}
}

func TestAdmissionCorrelation(t *testing.T) {
	for _, tc := range []struct {
		current string
		header  []string
		want    string
	}{
		{"existing", []string{"untrusted"}, "existing"},
		{"", []string{"first", "later"}, "first"},
		{"", nil, ""},
		{"", []string{"\r\n"}, ""},
	} {
		ctx := callctx.With(t.Context(), callctx.Meta{TenantID: "org", RequestID: tc.current})
		r := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
		for _, v := range tc.header {
			r.Header.Add(headerRequestID, v)
		}
		w := httptest.NewRecorder()
		w.Header().Add(headerRequestID, "old")
		w.Header().Add(headerRequestID, "duplicate")
		var id string
		check := func(_ context.Context, req AdmissionRequest) (Permit, error) {
			id = req.RequestID()
			if id == "" || req.RequestID() != id || tc.want != "" && id != tc.want {
				t.Fatal("request ID")
			}
			return Permit{}, nil
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if callctx.From(r.Context()) != (callctx.Meta{RequestID: id, TenantID: "org"}) {
				t.Fatal("metadata")
			}
			w.WriteHeader(204)
		})
		Admit(nil, check)(handler).ServeHTTP(w, r)
		if w.Code != 204 || !slices.Equal(w.Header().Values(headerRequestID), []string{id}) ||
			!slices.Equal(r.Header.Values(headerRequestID), tc.header) || RequestIDFrom(ctx) != tc.current {
			t.Fatal("correlation changed")
		}
	}
}

func TestAdmissionCapabilitiesExpire(t *testing.T) {
	var saved AdmissionRequest
	var key AdmissionKey[string]
	step := func(ctx context.Context, req AdmissionRequest) (Permit, error) {
		saved = req
		return Permit{}, nil
	}
	check := func(req AdmissionRequest) {
		if req.PathValue("id") != "" || req.HeaderValues("X-Sample") != nil || req.RequestID() != "" ||
			key.Set(req, "late") == nil || req.SetResponseHeader("X-Sample", "late") == nil ||
			req.AfterResponse(func(context.Context, Response) {}) == nil {
			t.Error("late effect")
		}
	}
	check(AdmissionRequest{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() { check(saved) })
		}
		r.Header.Set("X-Sample", "changed")
		r.SetPathValue("id", "changed")
		w.WriteHeader(201)
		wg.Wait()
	})
	w := httptest.NewRecorder()
	Admit(nil, step)(h).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	check(saved)
	if w.Code != 201 || w.Header().Get("X-Sample") != "" {
		t.Fatal(w.Code, w.Header())
	}
}

func TestAdmissionNoFalseCompletion(t *testing.T) {
	var releases int
	check := func(ctx context.Context, req AdmissionRequest) (Permit, error) {
		req.OnRelease(func() { releases++ })
		return Permit{}, req.AfterResponse(func(context.Context, Response) {
			t.Fatal("incomplete exchange reported")
		})
	}
	r := httptest.NewRequest("GET", "/", nil)
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	Admit(nil, check)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil || c != local {
			t.Fatal(err)
		}
	})).ServeHTTP(takeoverWriter{httptest.NewRecorder(), local}, r)
	w := httptest.NewRecorder()
	Recover(nil)(Admit(nil, check)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("handler")
	}))).ServeHTTP(w, r)
	if releases != 2 || w.Code != 500 {
		t.Fatal(releases, w.Code)
	}
}

func TestAdmissionRenderedRejection(t *testing.T) {
	for _, tc := range []struct {
		mime, data string
	}{
		{"text/html; charset=utf-8", "<h1>denied</h1>"},
		{"application/json; charset=utf-8", `{"error":"denied"}`},
	} {
		h := http.Header{
			"Content-Type":            {tc.mime},
			"Cache-Control":           {"no-store"},
			"Pragma":                  {"no-cache"},
			"Content-Security-Policy": {"default-src 'none'"},
		}
		check := func(_ context.Context, req AdmissionRequest) (Permit, error) {
			data := []byte(tc.data)
			err := RejectResponse(403, h, data)
			h.Set("Content-Type", "changed")
			data[0] = 'x'
			return Permit{}, err
		}
		w := httptest.NewRecorder()
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		Admit(nil, check)(nil).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 403 || w.Header().Get("Content-Type") != tc.mime || w.Body.String() != tc.data ||
			w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" ||
			!slices.Equal(w.Header().Values("Content-Security-Policy"), []string{"frame-ancestors 'none'", "default-src 'none'"}) {
			t.Fatal(w.Code, w.Header())
		}
	}
	for _, header := range []http.Header{
		nil, {"Content-Type": {"text/html"}}, {"Content-Type": {"application/json"}},
		{"Content-Type": {"text/plain; charset=utf-8"}, "content-type": {"text/plain; charset=utf-8"}},
		{"Content-Type": {"text/plain; charset=utf-8"}, "Content-Length": {"8"}},
		{"Content-Type": {"text/plain; charset=utf-8"}, "Cache-Control": {"public"}},
		{"Content-Type": {"text/plain; charset=utf-8"}, "X-Actor-ID": {"not allowed"}},
		{"Content-Type": {"text/plain; charset=utf-8"}, "Content-Security-Policy": {"x\r\ny"}},
	} {
		w := httptest.NewRecorder()
		Admit(nil, func(context.Context, AdmissionRequest) (Permit, error) {
			return Permit{}, RejectResponse(403, header, []byte("not json"))
		})(nil).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 500 {
			t.Fatal(header, w.Code)
		}
	}
}

func TestAdmissionTerminalPage(t *testing.T) {
	const policy = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; style-src 'self'"
	var observed bool
	check := func(ctx context.Context, req AdmissionRequest) (Permit, error) {
		id := req.RequestID()
		if id == "" {
			t.Fatal("request ID not assigned")
		}
		err := req.AfterResponse(func(ctx context.Context, e Response) {
			observed = true
			if RequestIDFrom(ctx) != id || e.Status != 403 {
				t.Fatal("observer correlation")
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		return Permit{}, RejectResponse(403, http.Header{"Content-Type": {"text/html; charset=utf-8"}, "Content-Security-Policy": {policy}}, []byte("<h1>Denied</h1>"))
	}
	w := httptest.NewRecorder()
	SecurityHeaders(SecurityHeadersOptions{})(Admit(nil, check)(nil)).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if !observed || !slices.Equal(w.Header().Values("Content-Security-Policy"), []string{policy}) || w.Header().Get(headerRequestID) == "" {
		t.Fatal("page policy or response correlation")
	}
}
