package httpserver_test

import (
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract/wire"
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
		got, err := httpserver.JSONFields(r, fields, nil)
		if (err == nil) != tc.ok || tc.ok && (got["id"] != "k" || got["action"] != "set" || got["title"] != "demo") {
			t.Fatal(tc.url, len(tc.body), got, err)
		}
	}
}

func TestFieldProblemUsesLogicalName(t *testing.T) {
	for _, body := range []string{`{}`, `{"key":null}`, `{"key":"sensitive","key":"other"}`, `{"key":17}`, `{"key":" "}`, `{"sensitive":"value"}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		_, err := httpserver.JSONFields(r, map[string]string{"id": "body.key"}, nil)
		if err == nil {
			t.Fatal("missing error")
		}
		p := apperr.From(err).Problem()
		if p.Status != 422 || p.Code != apperr.CodeInvalidArgument || len(p.Details) > 1 {
			t.Fatal(p)
		}
		if strings.Contains(body, `"sensitive":`) {
			if len(p.Details) > 0 {
				t.Fatal("unknown field echoed")
			}
		} else if p.Details["field"] != "id" {
			t.Fatal(p)
		}
	}
}

// TestBodyAliasProblemBoundary observes both sides of the generated binding.
// The decoder sees the JSON key. JSONFields matches "body."+key to the
// declared source and substitutes only the root of a known field path.
func TestBodyAliasProblemBoundary(t *testing.T) {
	rule := wire.Rule{Items: &wire.Rule{Fields: map[string]wire.Rule{"cost": {}}}, MaxItems: 3}
	for _, tc := range []struct{ body, decoded, bound string }{
		{`{"key":[],"key":[]}`, "key", "id"},
		{`{"key":[{"cost":"x","cost":"y"}]}`, "key[0].cost", "id[0].cost"},
		{`{"key":[],"unknown":"private"}`, "", ""},
	} {
		_, raw := wire.DecodeFields([]byte(tc.body), map[string]wire.Rule{"key": rule})
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		_, bound := httpserver.JSONFields(r, map[string]string{"id": "body.key"}, map[string]wire.Rule{"id": rule})
		for _, step := range []struct {
			err  error
			want string
		}{{raw, tc.decoded}, {bound, tc.bound}} {
			if !apperr.Is(step.err, apperr.CodeInvalidArgument) {
				t.Fatalf("expected invalid argument, got %v", step.err)
			}
			details := apperr.From(step.err).Details()
			if step.want == "" {
				if len(details) != 0 {
					t.Fatal("unknown key must not become a field path")
				}
			} else if len(details) != 1 || details["field"] != step.want {
				t.Fatalf("got %v, want field %s", details, step.want)
			}
		}
	}
}

func TestCommandBodyPresence(t *testing.T) {
	for _, tc := range []struct {
		optionalField bool
		body          string
		ok            bool
	}{
		{false, "", true}, {false, "{}", false}, {false, "null", false}, {false, " ", false},
		{true, "", false}, {true, "{}", true}, {true, "null", false},
	} {
		fields := map[string]string{"id": "path.id"}
		if tc.optionalField {
			fields["note"] = "body.note"
		}
		r := httptest.NewRequest("POST", "/items/k/actions/archive", strings.NewReader(tc.body))
		r.SetPathValue("id", "k")
		r.Header.Set("Content-Type", "application/json")
		got, err := httpserver.JSONFields(r, fields, map[string]wire.Rule{"note": {Optional: true}})
		if (err == nil) != tc.ok || tc.ok && got["id"] != "k" {
			t.Errorf("%+v: got %v, err %v", tc, got, err)
		}
	}
}
