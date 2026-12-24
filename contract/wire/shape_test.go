package wire

import (
	"github.com/forgeplex/appkit/apperr"
	"testing"
)

func TestComposite(t *testing.T) {
	r := Rule{Items: &Rule{Fields: map[string]Rule{"id": {}, "title": {}}}, MinItems: 1, MaxItems: 2}
	fields := map[string]Rule{"lines": r}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ raw, path string }{
		{`null`, "lines"}, {`[]`, "lines"}, {`[null]`, "lines[0]"},
		{`[{"id":"x"}]`, "lines[0].title"},
		{`[{"id":"x","title":"y","extra":"z"}]`, "lines[0]"},
		{`[{"id":"x","title":null}]`, "lines[0].title"},
		{`[{"id":"x","title":"y","\u0069d":"x"}]`, "lines[0].id"},
		{`[{"id":"a","title":"a"},{"id":"b","title":"b"},{"id":"c","title":"c"}]`, "lines"},
	} {
		_, err := DecodeFields([]byte(`{"lines":`+tc.raw+`}`), fields)
		if err == nil || apperr.From(err).Details()["field"] != tc.path {
			t.Fatalf("%s: %v", tc.raw, err)
		}
	}
	for _, raw := range []string{`{"lines":[{"id":"x","title":"y"}]}`, `{"lines":[{ "title":"y", "id":"x"}]}`} {
		got, err := DecodeFields([]byte(raw), fields)
		if err != nil || got["lines"] != `[{"id":"x","title":"y"}]` {
			t.Fatal(got, err)
		}
	}
	for _, rule := range []Rule{{Items: &Rule{}}, {Fields: map[string]Rule{}}, {MaxItems: 1}, {Items: &Rule{}, MaxItems: 1001}, {Items: &Rule{}, MaxItems: 1, Fields: map[string]Rule{"a": {}}}} {
		if rule.Check() == nil {
			t.Fatal(rule)
		}
	}
}

func TestOptionalScalar(t *testing.T) {
	opt := Rule{Optional: true, Enum: []string{"ok"}}
	row := Rule{Fields: map[string]Rule{"key": {}, "value": opt}}
	rules := map[string]Rule{"row": row, "state": opt}
	for _, body := range []string{`{"row":{"key":"x"}}`, `{"state":"ok","row":{"key":"x","value":"ok"}}`} {
		if _, err := DecodeReply([]byte(body), rules); err != nil {
			t.Fatal(body, err)
		}
	}
	for _, body := range []string{`{}`, `{"row":{}}`, `{"row":{"key":"x","value":null}}`, `{"row":{"key":"x","value":"bad"}}`, `{"row":{"key":"x"},"state":null}`, `{"row":{"key":"x"},"state":""}`, `{"row":{"key":"x"},"state":"ok","state":"ok"}`} {
		if _, err := DecodeReply([]byte(body), rules); err == nil {
			t.Fatal(body)
		}
	}
	if _, err := DecodeFields([]byte(`{"row":{"key":"x"}}`), rules); err != nil {
		t.Fatal(err)
	}
	if opt.Validate("", (*string)(nil)) != nil || opt.Validate("", nil) == nil || opt.Validate("", "ok") == nil {
		t.Fatal("unexpected optional type")
	}
	if (Rule{Fields: map[string]Rule{"nested": {Optional: true, Fields: map[string]Rule{"x": {}}}}}).Check() != nil {
		t.Fatal("nested optional object should be allowed")
	}
	if (Rule{Items: &opt, MaxItems: 1}).Check() == nil {
		t.Fatal("optional array item should still be rejected")
	}
}

func TestOptionalCommandArray(t *testing.T) {
	rule := Rule{Optional: true, Items: &Rule{}, MaxItems: 2, Sensitive: true}
	if err := rule.Check(); err != nil {
		t.Fatal(err)
	}
	fields := map[string]Rule{"tags": rule}
	for _, body := range []string{`{"tags":null}`, `{"tags":[null]}`, `{"tags":""}`, `{"tags":["one","two","three"]}`, `{"tags":[],"tags":[]}`} {
		if _, err := DecodeFields([]byte(body), fields); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	if out, err := DecodeFields([]byte("{}"), fields); err != nil || len(out) != 0 {
		t.Fatal("missing array", out, err)
	}
	if out, err := DecodeFields([]byte(`{"tags":[]}`), fields); err != nil || out["tags"] != "[]" {
		t.Fatal("empty array", out, err)
	}
	rule.MinItems = 1
	if rule.Validate("tags", []string(nil)) != nil || rule.Validate("tags", []string{}) == nil || rule.Validate("tags", []string{"one"}) != nil || rule.Validate("tags", nil) == nil {
		t.Fatal("local array presence")
	}
	rule.Sensitive = false
	if (Rule{Fields: map[string]Rule{"tags": rule}}).Check() != nil {
		t.Fatal("nested optional array should be allowed")
	}
}

func TestOptionalCommandObject(t *testing.T) {
	type details struct {
		Label string `json:"label"`
	}
	rule := Rule{Optional: true, Fields: map[string]Rule{"label": {}}}
	if err := rule.Check(); err != nil {
		t.Fatal(err)
	}
	if rule.Validate("details", (*details)(nil)) != nil || rule.Validate("details", &details{Label: "ok"}) != nil {
		t.Fatal("valid object rejected")
	}
	for _, bad := range []any{nil, (*string)(nil), &details{}, details{Label: "ok"}} {
		if rule.Validate("details", bad) == nil {
			t.Fatal("invalid object accepted")
		}
	}
}

func TestSensitiveArrayPresence(t *testing.T) {
	rows := Rule{Sensitive: true, Optional: true, MaxItems: 2, Items: &Rule{Fields: map[string]Rule{"sku": {}, "note": {Optional: true}}}}
	if err := rows.Check(); err != nil {
		t.Fatal(err)
	}
	fields := map[string]Rule{"rows": rows}
	seen := map[string]bool{}
	for _, body := range []string{`{}`, `{"rows":[]}`, `{"rows":[{"sku":"a"}]}`, `{"rows":[{"sku":"a","note":"x"}]}`} {
		out, err := DecodeFields([]byte(body), fields)
		if err != nil || seen[out["rows"]] {
			t.Fatal("lost array or field presence", err)
		}
		seen[out["rows"]] = true
	}
	for _, body := range []string{`{"rows":null}`, `{"rows":[null]}`, `{"rows":[{"sku":"a","note":null}]}`, `{"rows":[{"sku":"a","note":""}]}`, `{"rows":[{"sku":"a","note":"x","note":"y"}]}`, `{"rows":[{"note":"x"}]}`} {
		if _, err := DecodeFields([]byte(body), fields); err == nil {
			t.Fatal("accepted malformed row")
		}
	}
}
