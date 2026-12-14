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

func TestOptionalReplyScalar(t *testing.T) {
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
	if _, err := DecodeFields([]byte(`{"row":{"key":"x"}}`), rules); err == nil {
		t.Fatal("request relaxed")
	}
	if opt.Validate("", (*string)(nil)) != nil || opt.Validate("", nil) == nil || opt.Validate("", "ok") == nil {
		t.Fatal("unexpected optional type")
	}
	for _, r := range []Rule{{Optional: true, Fields: map[string]Rule{"x": {}}}, {Items: &opt, MaxItems: 1}} {
		if r.Check() == nil {
			t.Fatal(r)
		}
	}
}
