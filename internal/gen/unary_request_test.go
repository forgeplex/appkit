package gen_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/internal/gen"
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

// The same DTO can be a request field, a reply field and a stream payload.
// Its JSON representation must not depend on who consumes it.
func TestUnarySliceTagsStayOnRequest(t *testing.T) {
	for _, version := range []string{"1", "2"} {
		t.Run(version, func(t *testing.T) {
			spec := `version: ` + version + `
package: fixture
system: sample
types:
  - name: Shared
    fields:
      - {name: nested, type: "[]string"}
methods:
  - name: Echo
    path: /echo
    doc: Exchange a shared value.
    request:
      - {name: item, type: Shared}
      - {name: labels, type: "[]string"}
    response:
      - {name: item, type: Shared}
      - {name: values, type: "[]string"}
`
			suffix := ""
			if version == "2" {
				suffix = "_v2"
				spec = strings.Replace(spec, "path: /echo", "kind: unary\n    path: /v2/echo", 1)
			}
			files, err := gen.RenderContractSource("contract.yaml", []byte(spec))
			if err != nil {
				t.Fatal(err)
			}
			source := string(files["service"+suffix+".gen.go"])
			client := string(files["client"+suffix+".gen.go"])
			if !strings.Contains(client, "json.Marshal(req, unaryOptions") || !strings.Contains(client, "json.Marshal(unaryInputShared") {
				t.Fatal("unary request lost its private encoder")
			}
			for _, tag := range []string{`"nested"`, `"nested,omitzero"`, `"labels,omitzero"`, `"values"`} {
				if !strings.Contains(source, "json:"+tag) {
					t.Errorf("missing JSON tag %s in %s", tag, source)
				}
			}
		})
	}
}
