package httpserver_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/httpserver"
)

type unreadableStream struct{}

func (unreadableStream) Read([]byte) (int, error) { panic("response checker consumed a stream") }
func (unreadableStream) Close() error             { panic("response checker closed a stream") }

func TestResponseContractReplay(t *testing.T) {
	c := httpserver.ResponseContract{Status: 202, Kind: "native", Headers: map[string]string{"Location": "", "Cache-Control": "no-store"}, Fields: map[string]wire.Rule{"id": {}, "status": {Enum: []string{"pending"}}}}
	ok := `{"id":"x","status":"pending"}`
	makeResponse := func(body string) *http.Response {
		return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {"/jobs/x"}, "Cache-Control": {"no-store"}, "Content-Type": {"application/json; charset=utf-8"}}}
	}
	if err := httpserver.CheckResponse(makeResponse(ok), c); err != nil {
		t.Fatal(err)
	}
	extra := `{"id":"x","status":"pending","custom":true}`
	if err := httpserver.CheckResponse(makeResponse(extra), c); err == nil {
		t.Error("ignored undeclared property")
	}
	c.Open = true
	if err := httpserver.CheckResponse(makeResponse(extra), c); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"id":"x","status":"pending","ID":"y"}`, `{"id":"x","status":"pending","extra":{"one":1,"one":2}}`, "{\"id\":\"\xff\",\"status\":\"pending\"}", "", `{}`, `null`, `{"id":"x","ID":"y"}`, `{"id":"x","status":"done"}`, `{"id":"x","status":"pending","\u0069d":"y"}`, ok + `{}`, `{"id":"x","status":"pending","extra":1,"extra":2}`} {
		if err := httpserver.CheckResponse(makeResponse(raw), c); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, mutate := range []func(*http.Response){
		func(r *http.Response) { r.StatusCode = 200 }, func(r *http.Response) { r.Header.Set("Cache-Control", "private") },
		func(r *http.Response) { r.Header.Del("Location") }, func(r *http.Response) { r.Header["location"] = []string{"extra"} },
		func(r *http.Response) { r.Header.Add("Location", "other") }, func(r *http.Response) { r.Header.Set("Content-Type", "text/html") },
		func(r *http.Response) { r.Header.Set("Location", "hidden\r\nno") }, func(r *http.Response) { r.Body = nil },
	} {
		r := makeResponse(ok)
		mutate(r)
		if err := httpserver.CheckResponse(r, c); err == nil || strings.Contains(err.Error(), "hidden") {
			t.Error("bad response accepted or disclosed", err)
		}
	}
	for _, tc := range []struct {
		status int
		kind   string
		header http.Header
	}{
		{200, "sse", http.Header{"Content-Type": {"text/event-stream"}}},
		{101, "websocket", http.Header{"Upgrade": {"WebSocket"}, "Connection": {"keep-alive, Upgrade"}, "Sec-Websocket-Accept": {"known-value"}}},
	} {
		r := &http.Response{StatusCode: tc.status, Header: tc.header, Body: unreadableStream{}}
		c := httpserver.ResponseContract{Status: tc.status, Kind: tc.kind}
		if err := httpserver.CheckResponse(r, c); err != nil {
			t.Fatal(err)
		}
		r.Header = nil
		if err := httpserver.CheckResponse(r, c); err == nil {
			t.Fatal("missing handshake", tc.kind)
		}
	}
}

func TestResponseContractHeaderValidation(t *testing.T) {
	c := httpserver.ResponseContract{Status: 200, Kind: "json", Headers: map[string]string{"Location": "", "Cache-Control": "no-store"}}
	for _, h := range []http.Header{nil, {"location": {"ok"}, "Location": {"two"}}, {"Location": {"ok", "two"}}, {"Location": {}}, {"Location": {"a\nb"}}, {"Location": {"ok"}, "Cache-Control": {"public"}}, {"Location": {"ok"}, "Set-Cookie": {"secret"}}} {
		w := httptest.NewRecorder()
		c.Write(w, h, map[string]any{})
		if w.Code != 500 || w.Header().Get("Location") != "" || strings.Contains(w.Body.String(), "secret") {
			t.Error(w.Code, w.Header(), w.Body.String())
		}
	}
	for _, name := range []string{"X-Actor-Id", "x-Accel-Redirect", "Set-Cookie", "X-Request-ID", "x-step-up", "content-length", "Content-Type", "x-FORWARDED-for", "X-Actor_Id", "X-Test\r\nBad", "X-Actor-", "Authorization", "connection", "X-Tenant-ID"} {
		w := httptest.NewRecorder()
		c.Headers = map[string]string{name: "private"}
		c.Write(w, nil, map[string]any{})
		if w.Code != 500 || w.Header().Get(name) == "private" || w.Header().Get("Content-Type") != "application/problem+json" {
			t.Error(name, w.Code, w.Header())
		}
	}
}

func TestNativeMapKeysMatchWire(t *testing.T) {
	labels := wire.Rule{StringMapBytes: 512}
	for _, open := range []bool{false, true} {
		c := httpserver.ResponseContract{Status: 200, Kind: "native", Open: open, Fields: map[string]wire.Rule{
			"labels":  labels,
			"batches": {Items: &wire.Rule{Fields: map[string]wire.Rule{"tags": labels}}, MaxItems: 2},
		}}
		for _, tt := range []struct {
			keys  string
			valid bool
		}{
			{`"A":"one","a":"two"`, true},
			{`"a":"one","\u0061":"two"`, false},
		} {
			raw := `{"labels":{` + tt.keys + `},"batches":[{"tags":{` + tt.keys + `}}]}`
			r := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(raw))}
			if err := httpserver.CheckResponse(r, c); (err == nil) != tt.valid {
				t.Errorf("open=%t valid=%t err=%v", open, tt.valid, err)
			}
		}
	}
}

func TestNativeArrayResponse(t *testing.T) {
	fields := map[string]wire.Rule{"id": {}}
	for _, tc := range []struct {
		raw          string
		strict, open bool
	}{
		{`[]`, true, true},
		{`[{"id":"a"},{"id":"b"}]`, true, true},
		{`[{"id":"a","more":42}]`, false, true},
		{`[{"id":"a"},{"other":"b"}]`, false, false},
		{`[{"id":"a","ID":"b"}]`, false, false},
		{`[{"id":"a","\u0069d":"b"}]`, false, false},
		{`[{"id":"a","other":{"x":0,"x":1}}]`, false, false},
		{`null`, false, false}, {`[null]`, false, false},
		{`{"id":"a"}`, false, false}, {`[[{"id":"a"}]]`, false, false},
		{`[{"id":42}]`, false, false}, {`[{"id":"a"}`, false, false},
		{`[{"id":"a"},]`, false, false}, {`[]{}`, false, false},
	} {
		for _, open := range []bool{false, true} {
			want := tc.strict
			if open {
				want = tc.open
			}
			c := httpserver.ResponseContract{Status: 201, Kind: "native", Fields: fields, Array: true, Open: open}
			r := &http.Response{StatusCode: 201, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(tc.raw))}
			if err := httpserver.CheckResponse(r, c); (err == nil) != want {
				t.Errorf("open=%t body=%q err=%v", open, tc.raw, err)
			}
		}
	}
}
