package httpserver_test

import (
	"github.com/forgeplex/appkit/httpserver"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBindOnlyDeclaredFields(t *testing.T) {
	fields := map[string]string{"id": "path.id", "action": "query.mode", "title": "body.label"}
	for _, tc := range []struct {
		url, body string
		ok        bool
	}{
		{"?mode=set", `{"label":"demo"}`, true},
		{"?mode=set", `{"label":"x","\u006cabel":"demo"}`, false},
		{"?mode=set", `{"label":"x"} {}`, false},
		{"?mode=set", `{"label":null}`, false},
		{"?mode=set", `{"label":"x","extra":1}`, false},
		{"?mode=set", `{"other":"x"}`, false},
		{"?mode=set&mode=x", `{"label":"demo"}`, false},
		{"?mode=set&y=x", `{"label":"demo"}`, false},
		{"?mode=set", strings.Repeat("x", 1<<20+1), false},
	} {
		r := httptest.NewRequest("POST", "/items/k"+tc.url, strings.NewReader(tc.body))
		r.SetPathValue("id", "k")
		r.Header.Set("Content-Type", "application/json")
		got, err := httpserver.JSONFields(r, fields)
		if (err == nil) != tc.ok || tc.ok && (got["id"] != "k" || got["action"] != "set" || got["title"] != "demo") {
			t.Fatal(tc.url, len(tc.body), got, err)
		}
	}
}
