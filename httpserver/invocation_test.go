package httpserver

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
)

func TestInvocationBounds(t *testing.T) {
	type input struct {
		Text  string
		Key   string
		Items []struct{ ID int }
	}
	calls := 0
	allowed := true
	h := Invocation(nil, 1, func(context.Context) error {
		if !allowed {
			return apperr.PermissionDenied("denied")
		}
		return nil
	}, func(_ context.Context, in input) (input, error) {
		calls++
		return in, nil
	})
	const valid = `{"Text":"test"}`
	limit := valid + strings.Repeat(" ", (1<<20)-len(valid))
	for _, c := range []struct {
		body string
		code int
	}{
		{valid + "\v", 422}, {`{"Key":"a","Key":"b"}`, 422},
		{`{"Items":` + strings.Repeat("[", 65) + strings.Repeat("]", 65) + "}", 422},
		{limit, 200},
		{limit + " ", 413},
		{"", 422},
		{"null", 422},
		{"[]", 422},
		{valid + valid, 422},
		{valid + "garbage", 422},
		{`{"notDeclared":"data"}`, 422},
		{`{"Items":[{"ID":1,"id":2}]}`, 422},
		{`{"Text":1}`, 422},
		{`{"Text":"one","\u0054ext":"two"}`, 422},
	} {
		for _, chunked := range []bool{true, false} {
			r := httptest.NewRequest("POST", "/invoke", strings.NewReader(c.body))
			if chunked {
				r.ContentLength = -1
			}
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.code {
				t.Fatalf("length %d chunked %t got %d want %d", len(c.body), chunked, w.Code, c.code)
			}
		}
	}
	for _, url := range []string{"/invoke", "/invoke?q=test"} {
		r := httptest.NewRequest("POST", url, strings.NewReader(valid))
		if url != "/invoke" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 422 {
			t.Fatal(w.Code)
		}
	}
	allowed = false
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/invoke", strings.NewReader(limit+" ")))
	if w.Code != 403 || calls != 2 {
		t.Fatal(w.Code, calls)
	}
}
