package idem

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit"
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
		values, err := httpserver.JSONFields(r, map[string]string{"title": "body.title", "code": "query.code"})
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
