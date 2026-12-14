package gen_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
	v1 "github.com/forgeplex/appkit/internal/gen/genfixture"
	v2 "github.com/forgeplex/appkit/internal/gen/genfixture_v2"
)

// A nil provider makes any dispatch of an invalid request fail this test.
func TestPublishedUnaryEnvelope(t *testing.T) {
	check := func(handler http.Handler, path, body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		var p apperr.Problem
		if rec.Code != 422 || rec.Header().Get("Content-Type") != "application/problem+json" || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Code != apperr.CodeInvalidArgument || strings.Contains(rec.Body.String(), "sentinel") {
			t.Fatalf("%s: unexpected rejection %d %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, body := range []string{`{"name":"sentinel"}{}`, `{"name":"a","\u006eame":"sentinel"}`, `{"Name":"sentinel"}`, `{"name":null}`, `{"name":"a","sentinel":false}`} {
		check(v1.NewHTTPHandler(nil), "/greet", body)
		check(v2.NewHTTPHandlerV2(nil), "/v2/ping", body)
	}
	check(v1.NewHTTPHandler(nil), "/stats", "{}")
}
