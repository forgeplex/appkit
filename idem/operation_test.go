package idem

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/httpserver"
)

func TestCheckOperationKey(t *testing.T) {
	for _, keys := range [][]string{nil, {""}, {"a", "a"}, {" "}, {" invalid"}, {"a\x1fb"}, {strings.Repeat("x", 257)}, {"valid"}} {
		r := httptest.NewRequest("POST", "/", nil)
		for _, key := range keys {
			r.Header.Add(HeaderKey, key)
		}
		want := len(keys) == 1 && keys[0] == "valid"
		if (CheckOperationKey(r) == nil) != want {
			t.Errorf("key validation %q", keys)
		}
	}
}

// The HTTP adapter owns the wire limit. An accepted JSON string may grow
// during fingerprinting, for example when encoding/json escapes '<'.
func TestOperationUsesDecodedFieldsWithoutASecondWireLimit(t *testing.T) {
	_, store := testStore(t)
	serve := Operation(store, slog.New(slog.DiscardHandler))
	ctx := appkit.WithActor(t.Context(), appkit.Actor{UserID: "u", TenantID: "t"})
	body := `{"title":"` + strings.Repeat("<", 192<<10) + `"}`
	calls := 0
	for _, tc := range []struct {
		query  string
		status int
		replay bool
	}{
		{"one", http.StatusCreated, false},
		{"one", http.StatusCreated, true},
		{"two", http.StatusUnprocessableEntity, false},
	} {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/items?code="+tc.query, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(HeaderKey, "fixture")
		values, err := httpserver.JSONFields(r, map[string]string{"title": "body.title", "code": "query.code"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		serve(w, r, values, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusCreated)
		}))
		if w.Code != tc.status || (w.Header().Get(HeaderReplayed) == "true") != tc.replay {
			t.Fatalf("query=%q got status=%d replay=%q body=%s", tc.query, w.Code, w.Header().Get(HeaderReplayed), w.Body)
		}
	}
	if calls != 1 {
		t.Fatalf("got %d dispatches, want 1", calls)
	}
}

func TestNestedFingerprint(t *testing.T) {
	_, store := testStore(t)
	serve := Operation(store, slog.New(slog.DiscardHandler))
	ctx := appkit.WithActor(t.Context(), appkit.Actor{UserID: "u", TenantID: "t"})
	rules := map[string]wire.Rule{"items": {Items: &wire.Rule{Fields: map[string]wire.Rule{"a": {}, "b": {}}}, MaxItems: 2}}
	calls := 0
	for _, tc := range []struct {
		input  string
		status int
		replay bool
	}{
		{`{"lines":[{"a":"1","b":"x"},{"a":"2","b":"y"}]}`, 201, false},
		{`{"lines":[{"b":"x", "a":"1"},{"a":"2","b":"y"}]}`, 201, true},
		{`{"lines":[{"a":"2","b":"y"},{"a":"1","b":"x"}]}`, 422, false},
	} {
		r := httptest.NewRequestWithContext(ctx, "POST", "/v1/batches", strings.NewReader(tc.input))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(HeaderKey, "nested")
		values, err := httpserver.JSONFields(r, map[string]string{"items": "body.lines"}, rules)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		serve(w, r, values, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(201) }))
		if w.Code != tc.status || (w.Header().Get(HeaderReplayed) == "true") != tc.replay {
			t.Fatal(w.Code, w.Body)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestServiceOperationReplayScope(t *testing.T) {
	_, store := testStore(t)
	serve := Operation(store, slog.New(slog.DiscardHandler))
	calls := 0
	var principal appkit.ServicePrincipal
	verify := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(appkit.WithServicePrincipal(r.Context(), principal)))
		})
	}
	m := appkit.ModuleFunc("files", func(reg *appkit.Registry) error {
		reg.Permissions(appkit.PermissionDecl{Code: "files:write", Name: "Write", Category: "files"})
		reg.MountOperation("Create", "POST /items", "files:write", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serve(w, r, map[string]string{"item": "x"}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(201) }))
		}))
		return nil
	})
	a := appkit.New([]appkit.Module{m}, appkit.Security(appkit.SecurityInternalService), appkit.Middleware(verify), appkit.ExposeOperations(appkit.OperationBinding{Operation: "files.Create", Audience: "service"}))
	if err := a.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		issuer, merchant, key string
		allowed, replay       bool
		want                  int
	}{
		{"one", "m", "k", true, false, 201}, {"one", "m", "k", false, false, 403}, {"one", "m", "rotated", true, true, 201},
		{"two", "m", "k", true, false, 201}, {"one", "other", "k", true, false, 201},
	} {
		principal = appkit.ServicePrincipal{Subject: "worker", TenantID: "t", Issuer: tc.issuer, MerchantID: tc.merchant, KeyID: tc.key}
		if tc.allowed {
			principal.OperationPermissions = []string{"files:write"}
		}
		req := httptest.NewRequestWithContext(t.Context(), "POST", "/items", nil)
		req.Header.Set(HeaderKey, "request")
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, req)
		if w.Code != tc.want || (w.Header().Get(HeaderReplayed) == "true") != tc.replay {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if calls != 3 {
		t.Fatalf("business calls %d", calls)
	}
}

func TestSingleDeliveryOperation(t *testing.T) {
	pool, store := testStore(t)
	ctx := appkit.WithActor(t.Context(), appkit.Actor{UserID: "u", TenantID: "t"})
	log := slog.New(slog.DiscardHandler)
	single, normal := SingleDeliveryOperation(store, log), Operation(store, log)
	calls := 0
	request := func(key, value string, once bool) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/items", nil)
		r.Header.Set(HeaderKey, key)
		w := httptest.NewRecorder()
		serve := single
		if !once {
			serve = normal
		}
		serve(w, r, map[string]string{"field": value}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if once {
				cw, ok := w.(*captureWriter)
				if !ok || !cw.discard {
					t.Fatal("response capture enabled")
				}
			}
			w.Header().Set("X-Receipt", "fixture")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("first-only"))
		}))
		if once && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("missing cache control")
		}
		return w
	}
	w := request("first", "one", true)
	if w.Code != 201 || w.Body.String() != "first-only" {
		t.Fatal("first delivery")
	}
	var markers int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+store.tbl+" WHERE state='executed' AND status=201 AND body IS NULL AND headers IS NULL").Scan(&markers); err != nil || markers != 1 {
		t.Fatalf("stored markers=%d err=%v", markers, err)
	}
	check := func(key string) {
		w := request(key, "one", true)
		if w.Code != 409 || w.Header().Get(HeaderStatus) != StatusExecuted || w.Header().Get("X-Receipt") != "" || strings.Contains(w.Body.String(), "first-only") {
			t.Fatal("replayed restricted result")
		}
	}
	check("first")
	if request("first", "two", true).Code != 422 || calls != 1 {
		t.Fatal("changed payload or executed twice")
	}
	if request("old", "one", false).Code != 201 {
		t.Fatal("old result")
	}
	check("old")
	if calls != 2 {
		t.Fatal("executed again")
	}
}
