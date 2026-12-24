package httpserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/contract/wire"
)

func TestResponseContractBoundariesAndUnions(t *testing.T) {
	// Typed top-level JSON array write & check
	arrContract := ResponseContract{
		Status: 200,
		Kind:   "json",
		Array:  true,
		Fields: map[string]wire.Rule{
			"orderId":   {},
			"processed": {Type: "int"},
			"ok":        {Type: "bool"},
		},
	}
	rec := httptest.NewRecorder()
	arrContract.WriteArray(rec, nil, []map[string]any{
		{"orderId": "ord-1", "processed": 0, "ok": false},
	})
	res := rec.Result()
	if res.StatusCode != 200 {
		t.Fatalf("got status %d", res.StatusCode)
	}
	if err := CheckResponse(res, arrContract); err != nil {
		t.Fatalf("CheckResponse array failed: %v", err)
	}

	// Same-status union (array OR paginated object on 200)
	pageContract := ResponseContract{
		Status: 200,
		Kind:   "json",
		Fields: map[string]wire.Rule{
			"total": {Type: "int"},
			"items": {Items: &wire.Rule{Fields: map[string]wire.Rule{"orderId": {}}}, MaxItems: 100},
		},
	}
	for _, body := range []string{
		`[{"orderId":"ord-1","processed":2,"ok":true}]`,
		`{"total":1,"items":[{"orderId":"ord-1"}]}`,
	} {
		r := &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		if err := CheckResponse(r, arrContract, pageContract); err != nil {
			t.Fatalf("union failed for %s: %v", body, err)
		}
	}

	// Explicit boundaries: binary, redirect, passthrough
	binRes := &http.Response{
		StatusCode: 206,
		Header:     http.Header{"Content-Type": {"application/pdf"}},
		Body:       io.NopCloser(strings.NewReader("%PDF-1.7")),
	}
	if err := CheckResponse(binRes, ResponseContract{Status: 206, Kind: "binary", Media: "application/pdf"}); err != nil {
		t.Fatalf("binary check failed: %v", err)
	}
	if err := CheckResponse(binRes, ResponseContract{Status: 206, Kind: "binary", Media: "text/csv"}); err == nil {
		t.Fatal("expected binary media mismatch")
	}

	redirRes := &http.Response{
		StatusCode: 303,
		Header:     http.Header{"Location": {"/login"}, "Set-Cookie": {"sid=1"}, "Content-Type": {"text/html"}},
		Body:       io.NopCloser(strings.NewReader("<html>redirect</html>")),
	}
	if err := CheckResponse(redirRes, ResponseContract{Status: 303, Kind: "redirect"}); err != nil {
		t.Fatalf("redirect check failed: %v", err)
	}

	passRes := &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"application/xml"}},
		Body:       io.NopCloser(strings.NewReader("<ok/>")),
	}
	if err := CheckResponse(passRes, ResponseContract{Status: 200, Kind: "passthrough"}); err != nil {
		t.Fatalf("passthrough check failed: %v", err)
	}
}
