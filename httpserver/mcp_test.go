package httpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
)

func TestMCPHandler(t *testing.T) {
	type input struct {
		Name  string `json:"name" validate:"min_length=2"`
		Count *int   `json:"count,omitempty" validate:"min=1"`
	}
	tool := NewTypedMCPTool("echo", "Echo input", func(ctx context.Context, in input) (input, error) {
		switch in.Name {
		case "bad":
			return input{}, nil
		case "deny":
			return input{}, apperr.PermissionDenied("denied")
		}
		return in, nil
	})
	for _, args := range []string{`{"name":"a"}`, `{"name":"ok","extra":true}`, `{"name":"ok","count":0}`, `{"name":"ok","name":"aa"}`, `{"name":"ok"} {}`} {
		if _, err := tool.Call(t.Context(), json.RawMessage(args)); !apperr.Is(err, apperr.CodeInvalidArgument) {
			t.Errorf("%s: %v", args, err)
		}
	}
	if _, err := tool.Call(t.Context(), json.RawMessage(`{"name":"bad"}`)); !apperr.Is(err, "INVALID_OUTPUT") {
		t.Fatal(err)
	}
	h := NewMCPHandler(nil, "demo", "1", []MCPTool{tool}, []MCPResource{
		{URITemplate: "doc://notes/{id}", Name: "note", Description: "Read note", MimeType: "text/plain", Read: func(_ context.Context, uri string) (string, error) { return "read " + uri, nil }},
		{URITemplate: "doc://notes/latest", Name: "latest", MimeType: "text/plain", Read: func(context.Context, string) (string, error) { return "latest note", nil }},
	})
	for _, tc := range []struct{ method, params, want string }{
		{"initialize", "{}", `"protocolVersion":"2025-03-26"`},
		{"initialize", "{}", `"serverInfo":{"name":"demo","version":"1"}`},
		{"tools/list", "{}", `"required":["name"]`},
		{"tools/list", "{}", `"minimum":1,"type":"integer"`},
		{"tools/call", `{"name":"echo","arguments":{"name":"ok"}}`, `"text":"{\"name\":\"ok\"}"`},
		{"tools/call", `{"name":"echo","arguments":{"name":"deny"}}`, `"isError":true`},
		{"tools/call", `{"name":"echo","arguments":{}}`, `"isError":true`},
		{"tools/call", `{"name":"missing"}`, `"code":-32602`},
		{"resources/list", "{}", `"uri":"doc://notes/latest"`},
		{"resources/templates/list", "{}", `"uriTemplate":"doc://notes/{id}"`},
		{"resources/read", `{"uri":"doc://notes/42"}`, `"text":"read doc://notes/42"`},
		{"resources/read", `{"uri":"doc://notes/latest"}`, `"text":"latest note"`},
		{"resources/read", `{"uri":"doc://notes/42/extra"}`, `"code":-32002`},
		{"unknown", "{}", `"code":-32601`},
	} {
		body := `{"jsonrpc":"2.0","id":9007199254740993,"method":"` + tc.method + `","params":` + tc.params + `}`
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		got := w.Body.String()
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) || !strings.Contains(got, tc.want) || !strings.Contains(got, `"id":9007199254740993`) {
			t.Errorf("%s want %s got %s", tc.method, tc.want, got)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)))
	if w.Code != 202 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 405 {
		t.Fatal(w.Code)
	}

	empty := NewMCPHandler(nil, "empty", "1", nil, nil)
	for _, tc := range []struct{ method, want string }{
		{"tools/list", `"tools":[]`},
		{"resources/list", `"resources":[]`},
		{"resources/templates/list", `"resourceTemplates":[]`},
	} {
		w := httptest.NewRecorder()
		empty.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+tc.method+`","params":{}}`)))
		if !strings.Contains(w.Body.String(), tc.want) {
			t.Fatalf("%s want %s got %s", tc.method, tc.want, w.Body.String())
		}
	}

	guarded := NewMCPHandler(nil, "guarded", "1", []MCPTool{
		NewTypedMCPTool("public_echo", "public tool", func(_ context.Context, in input) (input, error) {
			return in, nil
		}),
		NewTypedMCPTool("secret", "guarded tool", func(_ context.Context, in input) (input, error) {
			return in, nil
		}).WithAuthorize(func(context.Context) error { return apperr.PermissionDenied("no secret perm") }),
	}, []MCPResource{
		{
			URITemplate: "public://doc",
			Name:        "public",
			MimeType:    "text/plain",
			Read:        func(context.Context, string) (string, error) { return "ok", nil },
		},
		{
			URITemplate: "secret://doc",
			Name:        "secret",
			MimeType:    "text/plain",
			Authorize:   func(context.Context) error { return apperr.PermissionDenied("no resource perm") },
			Read:        func(context.Context, string) (string, error) { return "leaked", nil },
		},
		{
			URITemplate: "secret://{id}",
			Name:        "secret_tpl",
			MimeType:    "text/plain",
			Authorize:   func(context.Context) error { return apperr.PermissionDenied("no template perm") },
			Read:        func(context.Context, string) (string, error) { return "leaked", nil },
		},
	})
	w = httptest.NewRecorder()
	guarded.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":10,"method":"ping","params":{}}`)))
	if !strings.Contains(w.Body.String(), `"result":{}`) {
		t.Fatalf("expected ping ok, got %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	guarded.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":11,"method":"tools/list","params":{}}`)))
	if !strings.Contains(w.Body.String(), `"public_echo"`) || strings.Contains(w.Body.String(), `"secret"`) {
		t.Fatalf("tools/list leaked unauthorized tool: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	guarded.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":12,"method":"resources/list","params":{}}`)))
	if !strings.Contains(w.Body.String(), `"public://doc"`) || strings.Contains(w.Body.String(), `"secret://doc"`) {
		t.Fatalf("resources/list leaked unauthorized resource: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	guarded.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":13,"method":"resources/templates/list","params":{}}`)))
	if !strings.Contains(w.Body.String(), `"resourceTemplates":[]`) {
		t.Fatalf("resources/templates/list leaked unauthorized template: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	guarded.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"secret","arguments":{"name":"ok"}}}`)))
	if !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "PERMISSION_DENIED") {
		t.Fatalf("expected tool permission denial, got %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	guarded.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"secret://doc"}}`)))
	if !strings.Contains(w.Body.String(), `"code":-32003`) || !strings.Contains(w.Body.String(), "PERMISSION_DENIED") {
		t.Fatalf("expected resource permission denial, got %s", w.Body.String())
	}
}
